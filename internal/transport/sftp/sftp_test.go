package sftp

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/Br3n0k/deployer/internal/config"
	"github.com/Br3n0k/deployer/internal/transport"
	"github.com/Br3n0k/deployer/internal/transport/contract"
)

var bg = context.Background()

// env monta um Options hermético: sem agente real, sem ~/.ssh real, known_hosts temporário.
func env(t *testing.T, s *testServer, vars map[string]string) (Options, *[]string) {
	t.Helper()
	var warns []string
	return Options{
		KnownHostsPath: knownHostsFor(t, s),
		Getenv:         func(k string) string { return vars[k] },
		HomeDir:        t.TempDir(),
		NoAgent:        true,
		Warn:           func(m string) { warns = append(warns, m) },
	}, &warns
}

func target(s *testServer) *config.Target {
	return &config.Target{Name: "t", Type: "sftp", Host: "127.0.0.1", Port: s.port, User: "u", Concurrency: 3}
}

func passwordTransport(t *testing.T, o srvOpts) (transport.Transport, *testServer) {
	t.Helper()
	o.password = "pw"
	s := startServer(t, o)
	op, _ := env(t, s, map[string]string{"PW": "pw"})
	tg := target(s)
	tg.PasswordEnv = "PW"
	tr, err := Dial(bg, tg, op)
	if err != nil {
		t.Fatal(err)
	}
	return tr, s
}

func TestContractInMem(t *testing.T) {
	// O InMemHandler não persiste modo (Setstat só trata tamanho).
	contract.RunWith(t, func(t *testing.T) (transport.Transport, string) {
		tr, _ := passwordTransport(t, srvOpts{})
		if err := tr.Mkdir(bg, "/work"); err != nil {
			t.Fatal(err)
		}
		return tr, "/work"
	}, contract.Opts{SkipChmod: true})
}

func TestContractRealFS(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("o servidor sftp real usa caminhos POSIX")
	}
	contract.Run(t, func(t *testing.T) (transport.Transport, string) {
		dir := t.TempDir()
		tr, _ := passwordTransport(t, srvOpts{realFS: dir})
		return tr, filepath.ToSlash(dir)
	})
}

func TestUnknownHostFails(t *testing.T) {
	s := startServer(t, srvOpts{password: "pw"})
	op, _ := env(t, s, map[string]string{"PW": "pw"})
	op.KnownHostsPath = filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(op.KnownHostsPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tg := target(s)
	tg.PasswordEnv = "PW"
	_, err := Dial(bg, tg, op)
	var uh ErrUnknownHost
	if !errors.As(err, &uh) {
		t.Fatalf("err = %v", err)
	}
	if !strings.HasPrefix(uh.Fingerprint, "SHA256:") || !strings.Contains(err.Error(), "--accept-new-host") {
		t.Fatalf("erro sem impressão ou sugestão: %v", err)
	}
	if b, _ := os.ReadFile(op.KnownHostsPath); len(b) != 0 {
		t.Fatal("known_hosts não deveria mudar sem AcceptNewHost")
	}
}

func TestMissingKnownHostsIsUnknown(t *testing.T) {
	s := startServer(t, srvOpts{password: "pw"})
	op, _ := env(t, s, map[string]string{"PW": "pw"})
	op.KnownHostsPath = filepath.Join(t.TempDir(), "sub", "known_hosts")
	tg := target(s)
	tg.PasswordEnv = "PW"
	_, err := Dial(bg, tg, op)
	var uh ErrUnknownHost
	if !errors.As(err, &uh) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(op.KnownHostsPath); err == nil {
		t.Fatal("não deveria criar known_hosts sem AcceptNewHost")
	}
}

func TestAcceptNewHostWrites(t *testing.T) {
	s := startServer(t, srvOpts{password: "pw"})
	op, _ := env(t, s, map[string]string{"PW": "pw"})
	op.AcceptNewHost = true
	op.KnownHostsPath = filepath.Join(t.TempDir(), ".ssh", "known_hosts") // não existe ainda
	tg := target(s)
	tg.PasswordEnv = "PW"
	tr, err := Dial(bg, tg, op)
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()
	b, _ := os.ReadFile(op.KnownHostsPath)
	if n := len(strings.Split(strings.TrimSpace(string(b)), "\n")); n != 1 || !strings.Contains(string(b), "ssh-ed25519") {
		t.Fatalf("known_hosts = %q", b)
	}
	// agora o host é conhecido: conecta sem AcceptNewHost
	op.AcceptNewHost = false
	tr, err = Dial(bg, tg, op)
	if err != nil {
		t.Fatalf("segundo Dial: %v", err)
	}
	tr.Close()
}

func TestChangedHostKeyIsHardError(t *testing.T) {
	s := startServer(t, srvOpts{password: "pw"})
	other, _ := newSigner(t)
	op, _ := env(t, s, map[string]string{"PW": "pw"})
	line := knownhosts.Line([]string{s.addr}, other.PublicKey()) + "\n"
	if err := os.WriteFile(op.KnownHostsPath, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	op.AcceptNewHost = true // nem com isso
	tg := target(s)
	tg.PasswordEnv = "PW"
	_, err := Dial(bg, tg, op)
	var ke *knownhosts.KeyError
	var uh ErrUnknownHost
	if err == nil || !errors.As(err, &ke) || len(ke.Want) == 0 || errors.As(err, &uh) {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(op.KnownHostsPath); string(b) != line {
		t.Fatal("known_hosts não pode ser alterado")
	}
}

func TestAuthKeyFromConfig(t *testing.T) {
	signer, priv := newSigner(t)
	s := startServer(t, srvOpts{keys: []ssh.PublicKey{signer.PublicKey()}})
	op, _ := env(t, s, nil)
	tg := target(s)
	tg.Key = filepath.Join(t.TempDir(), "k")
	writeKey(t, tg.Key, priv, "")
	tr, err := Dial(bg, tg, op)
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()
}

func TestAuthKeyWithPassphrase(t *testing.T) {
	signer, priv := newSigner(t)
	s := startServer(t, srvOpts{keys: []ssh.PublicKey{signer.PublicKey()}})
	tg := target(s)
	tg.Key = filepath.Join(t.TempDir(), "k")
	tg.PassphraseEnv = "PP"
	writeKey(t, tg.Key, priv, "frase-secreta")

	op, _ := env(t, s, map[string]string{"PP": "frase-secreta"})
	tr, err := Dial(bg, tg, op)
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()

	// sem a variável: a chave é pulada com aviso e a autenticação falha sem vazar nada
	op, warns := env(t, s, nil)
	_, err = Dial(bg, tg, op)
	if err == nil || len(*warns) != 1 || !strings.Contains((*warns)[0], tg.Key) {
		t.Fatalf("err = %v, avisos = %v", err, *warns)
	}

	// passphrase errada: erro, sem a passphrase na mensagem
	op, _ = env(t, s, map[string]string{"PP": "errada-123"})
	if _, err = Dial(bg, tg, op); err == nil || strings.Contains(err.Error(), "errada-123") {
		t.Fatalf("err = %v", err)
	}
}

func TestAuthEnvKey(t *testing.T) {
	signer, priv := newSigner(t)
	s := startServer(t, srvOpts{keys: []ssh.PublicKey{signer.PublicKey()}})
	kp := filepath.Join(t.TempDir(), "k")
	writeKey(t, kp, priv, "")
	op, _ := env(t, s, map[string]string{"DEPLOYER_SSH_KEY": kp})
	tr, err := Dial(bg, target(s), op)
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()
}

func TestAuthDefaultKey(t *testing.T) {
	signer, priv := newSigner(t)
	s := startServer(t, srvOpts{keys: []ssh.PublicKey{signer.PublicKey()}})
	op, _ := env(t, s, nil)
	writeKey(t, filepath.Join(op.HomeDir, ".ssh", "id_ed25519"), priv, "")
	tr, err := Dial(bg, target(s), op)
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()
}

func TestAuthAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("o agente do Windows é um pipe nomeado do sistema")
	}
	signer, priv := newSigner(t)
	s := startServer(t, srvOpts{keys: []ssh.PublicKey{signer.PublicKey()}})
	keyring := agent.NewKeyring()
	if err := keyring.Add(agent.AddedKey{PrivateKey: priv}); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(t.TempDir(), "agent.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { agent.ServeAgent(keyring, c); c.Close() }()
		}
	}()
	op, _ := env(t, s, map[string]string{"SSH_AUTH_SOCK": sock})
	op.NoAgent = false
	tr, err := Dial(bg, target(s), op)
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()
}

func TestAuthPasswordEnv(t *testing.T) {
	tr, _ := passwordTransport(t, srvOpts{})
	if c := tr.Caps(); !c.MTime || !c.Chmod || c.Parallel != 3 {
		t.Fatalf("caps = %+v", c)
	}
	tr.Close()
}

func TestSecretNotInError(t *testing.T) {
	s := startServer(t, srvOpts{password: "certa"})
	op, warns := env(t, s, map[string]string{"PW": "s3cr3t"})
	tg := target(s)
	tg.PasswordEnv = "PW"
	_, err := Dial(bg, tg, op)
	if err == nil {
		t.Fatal("senha errada deveria falhar")
	}
	if strings.Contains(err.Error(), "s3cr3t") || strings.Contains(strings.Join(*warns, "\n"), "s3cr3t") {
		t.Fatalf("segredo vazou: %v", err)
	}
}

func TestWriteWithoutPosixRenameOverwrites(t *testing.T) {
	tr, _ := passwordTransport(t, srvOpts{})
	defer tr.Close()
	tr.(*client).posixRename = false // o InMem recusa renomear por cima; força o caminho de fallback
	if err := tr.Write(bg, "/a", strings.NewReader("um"), 0); err != nil {
		t.Fatal(err)
	}
	if err := tr.Write(bg, "/a", strings.NewReader("dois"), 0); err != nil {
		t.Fatal(err)
	}
	rc, err := tr.Read(bg, "/a")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if b, _ := io.ReadAll(rc); string(b) != "dois" {
		t.Fatalf("got %q", b)
	}
}

type failReader struct{}

func (failReader) Read([]byte) (int, error) { return 0, errors.New("falhou") }

func TestWriteErrorLeavesNoTemp(t *testing.T) {
	tr, _ := passwordTransport(t, srvOpts{})
	defer tr.Close()
	if err := tr.Write(bg, "/a", failReader{}, 0); err == nil {
		t.Fatal("deveria falhar")
	}
	infos, err := tr.List(bg, "/", nil)
	if err != nil || len(infos) != 0 {
		t.Fatalf("sobrou %v, %v", infos, err)
	}
}

func TestReadMissingIsNotExist(t *testing.T) {
	tr, _ := passwordTransport(t, srvOpts{})
	defer tr.Close()
	if _, err := tr.Read(bg, "/nada"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}

func TestHome(t *testing.T) {
	tr, _ := passwordTransport(t, srvOpts{})
	defer tr.Close()
	if h, err := tr.Home(bg); err != nil || !strings.HasPrefix(h, "/") {
		t.Fatalf("Home = %q, %v", h, err)
	}
}

func TestKnownKeyTypeDiffersFromPreferred(t *testing.T) {
	// O servidor oferece ECDSA (preferida pelo cliente) e ed25519; o known_hosts só tem a ed25519.
	// O Dial repete pedindo ed25519 e a verificação passa; não é "chave mudou".
	s := startServer(t, srvOpts{password: "pw", ecdsa: true})
	op, _ := env(t, s, map[string]string{"PW": "pw"})
	tg := target(s)
	tg.PasswordEnv = "PW"
	tr, err := Dial(bg, tg, op)
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()
}
