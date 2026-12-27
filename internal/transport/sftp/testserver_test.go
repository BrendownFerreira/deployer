package sftp

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	psftp "github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// srvOpts configura o servidor SFTP de teste. realFS != "" serve esse diretório de verdade;
// vazio usa o InMemHandler.
type srvOpts struct {
	password  string
	keys      []ssh.PublicKey
	realFS    string
	ecdsa     bool                                   // oferece também uma chave de host ECDSA, que o cliente prefere à ed25519
	ecdsaOnly bool                                   // só chave de host ECDSA
	onCmd     func(r *psftp.Request) error           // observa pedidos de alteração (InMem); erro aborta o pedido
	big       *bigFile                               // serve este arquivo sintético em /big (só leitura)
	list      psftp.FileLister                       // responde às listagens no lugar do InMem
	noRDWR    bool                                   // recusa abrir para ler e gravar ao mesmo tempo (InMem)
	onAuth    func()                                 // chamado a cada tentativa de senha
	onExec    func(cmd string, stdout io.Writer) int // pedidos "exec"; devolve o exit-status
	onPacket  func(packet []byte)                    // cada pacote SFTP que o cliente manda (InMem), sem o tamanho
	refuse    ssh.RejectionReason                    // se não for 0, recusa as sessões depois da primeira (a do sftp)
}

type testServer struct {
	host ssh.PublicKey
	addr string // 127.0.0.1:porta
	port int
}

func newSigner(t *testing.T) (ssh.Signer, ed25519.PrivateKey) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s, priv
}

// writeKey grava a chave privada em PEM OpenSSH; passphrase vazia = sem cifra.
func writeKey(t *testing.T, path string, priv ed25519.PrivateKey, passphrase string) {
	t.Helper()
	var blk *pem.Block
	var err error
	if passphrase == "" {
		blk, err = ssh.MarshalPrivateKey(priv, "")
	} else {
		blk, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(blk), 0o600); err != nil {
		t.Fatal(err)
	}
}

func startServer(t *testing.T, o srvOpts) *testServer {
	t.Helper()
	hostSigner, _ := newSigner(t)
	cfg := &ssh.ServerConfig{}
	if o.ecdsaOnly {
		k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		hostSigner, _ = ssh.NewSignerFromKey(k)
	}
	cfg.AddHostKey(hostSigner)
	if o.ecdsa {
		k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		es, _ := ssh.NewSignerFromKey(k)
		cfg.AddHostKey(es)
	}
	if o.password != "" {
		cfg.PasswordCallback = func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if o.onAuth != nil {
				o.onAuth()
			}
			if string(pw) == o.password {
				return nil, nil
			}
			return nil, os.ErrPermission
		}
	}
	if len(o.keys) > 0 {
		cfg.PublicKeyCallback = func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			for _, a := range o.keys {
				if string(a.Marshal()) == string(k.Marshal()) {
					return nil, nil
				}
			}
			return nil, os.ErrPermission
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	handlers := psftp.InMemHandler()
	if o.onCmd != nil {
		handlers.FileCmd = hookCmd{handlers.FileCmd, o.onCmd}
	}
	if o.big != nil {
		handlers.FileGet, handlers.FileList = o.big, o.big
	}
	if o.list != nil {
		handlers.FileList = o.list
	}
	if o.noRDWR {
		handlers.FilePut = writeOnly{handlers.FilePut}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				serveConn(c, cfg, o, handlers)
			}()
		}
	}()
	t.Cleanup(func() { ln.Close() })
	port := ln.Addr().(*net.TCPAddr).Port
	return &testServer{host: hostSigner.PublicKey(), addr: net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), port: port}
}

func serveConn(c net.Conn, cfg *ssh.ServerConfig, o srvOpts, h psftp.Handlers) {
	defer c.Close()
	_, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	sessions := 0
	for nc := range chans {
		if sessions++; o.refuse != 0 && sessions > 1 {
			nc.Reject(o.refuse, "não")
			continue
		}
		if nc.ChannelType() != "session" {
			nc.Reject(ssh.UnknownChannelType, "só session")
			continue
		}
		ch, creqs, err := nc.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range creqs {
				if r.Type == "exec" && o.onExec != nil {
					var p struct{ Cmd string }
					if ssh.Unmarshal(r.Payload, &p) != nil {
						r.Reply(false, nil)
						continue
					}
					r.Reply(true, nil)
					n := o.onExec(p.Cmd, ch)
					ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(n)}))
					ch.Close()
					continue
				}
				ok := r.Type == "subsystem" && len(r.Payload) >= 4 && string(r.Payload[4:]) == "sftp"
				r.Reply(ok, nil)
				if !ok {
					continue
				}
				if o.realFS != "" {
					s, err := psftp.NewServer(ch, psftp.WithServerWorkingDirectory(o.realFS))
					if err == nil {
						s.Serve()
					}
				} else {
					var rw io.ReadWriteCloser = ch
					if o.onPacket != nil {
						rw = &tap{Channel: ch, on: o.onPacket}
					}
					psftp.NewRequestServer(rw, h).Serve()
				}
				ch.Close()
			}
		}()
	}
}

// knownHostsFor grava um known_hosts com a chave do servidor e devolve o caminho.
func knownHostsFor(t *testing.T, s *testServer) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(p, []byte(knownhosts.Line([]string{s.addr}, s.host)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// hookCmd observa cada pedido de alteração antes de repassá-lo ao handler em memória.
type hookCmd struct {
	psftp.FileCmder
	on func(*psftp.Request) error
}

func (h hookCmd) Filecmd(r *psftp.Request) error {
	if err := h.on(r); err != nil {
		return err
	}
	return h.FileCmder.Filecmd(r)
}

func (h hookCmd) PosixRename(r *psftp.Request) error {
	if err := h.on(r); err != nil {
		return err
	}
	return h.FileCmder.(psftp.PosixRenameFileCmder).PosixRename(r)
}

type writeOnly struct{ psftp.FileWriter }

func (writeOnly) OpenFile(*psftp.Request) (psftp.WriterAtReaderAt, error) {
	return nil, psftp.ErrSSHFxOpUnsupported
}

// tap separa os pacotes SFTP (tamanho de 4 bytes e conteúdo) do que o cliente manda.
type tap struct {
	ssh.Channel
	on  func([]byte)
	buf []byte
}

func (t *tap) Read(b []byte) (int, error) {
	n, err := t.Channel.Read(b)
	t.buf = append(t.buf, b[:n]...)
	for len(t.buf) >= 4 {
		size := int(binary.BigEndian.Uint32(t.buf))
		if len(t.buf) < 4+size {
			break
		}
		t.on(t.buf[4 : 4+size])
		t.buf = t.buf[4+size:]
	}
	return n, err
}
