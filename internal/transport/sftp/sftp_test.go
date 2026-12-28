package sftp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	psftp "github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/hooks"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/contract"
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
	}, contract.Opts{SkipChmod: true, AbsLinks: true})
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

func TestAuthSecretForms(t *testing.T) {
	signer, priv := newSigner(t)
	dir := t.TempDir()
	key, file := filepath.Join(dir, "k"), filepath.Join(dir, "segredo")
	writeKey(t, key, priv, "frase-secreta")
	if err := os.WriteFile(file, []byte("frase-secreta\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	withKey := srvOpts{keys: []ssh.PublicKey{signer.PublicKey()}}
	withPass := srvOpts{password: "frase-secreta"}
	for name, c := range map[string]struct {
		srv srvOpts
		mut func(*config.Target)
	}{
		"passphrase":      {withKey, func(tg *config.Target) { tg.Key, tg.Passphrase = key, "frase-secreta" }},
		"passphrase_file": {withKey, func(tg *config.Target) { tg.Key, tg.PassphraseFile = key, file }},
		"password":        {withPass, func(tg *config.Target) { tg.Password = "frase-secreta" }},
		"password_file":   {withPass, func(tg *config.Target) { tg.PasswordFile = file }},
	} {
		s := startServer(t, c.srv)
		tg := target(s)
		c.mut(tg)
		op, _ := env(t, s, nil)
		tr, err := Dial(bg, tg, op)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		tr.Close()
	}

	// arquivo que falta é erro com o nome do campo, mesmo com outra forma de entrar
	s := startServer(t, withPass)
	tg := target(s)
	tg.PasswordFile = filepath.Join(dir, "falta")
	op, _ := env(t, s, nil)
	if _, err := Dial(bg, tg, op); err == nil || !strings.Contains(err.Error(), "password_file") {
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
	tr.(*client).cur.posixRename = false // o InMem recusa renomear por cima; força o caminho de fallback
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

func keyTarget(t *testing.T, s *testServer, priv ed25519.PrivateKey) *config.Target {
	tg := target(s)
	tg.Key = filepath.Join(t.TempDir(), "k")
	writeKey(t, tg.Key, priv, "")
	return tg
}

// Regressão: o x/crypto só tenta um método por nome; uma chave recusada não pode
// esconder as seguintes (env, agente, padrão).
func TestRefusedKeyDoesNotHideNextKeys(t *testing.T) {
	good, goodPriv := newSigner(t)
	_, badPriv := newSigner(t)
	s := startServer(t, srvOpts{keys: []ssh.PublicKey{good.PublicKey()}})

	t.Run("env", func(t *testing.T) {
		kp := filepath.Join(t.TempDir(), "good")
		writeKey(t, kp, goodPriv, "")
		op, _ := env(t, s, map[string]string{"DEPLOYER_SSH_KEY": kp})
		tr, err := Dial(bg, keyTarget(t, s, badPriv), op)
		if err != nil {
			t.Fatal(err)
		}
		tr.Close()
	})
	t.Run("padrao", func(t *testing.T) {
		op, _ := env(t, s, nil)
		writeKey(t, filepath.Join(op.HomeDir, ".ssh", "id_ed25519"), goodPriv, "")
		tr, err := Dial(bg, keyTarget(t, s, badPriv), op)
		if err != nil {
			t.Fatal(err)
		}
		tr.Close()
	})
	t.Run("senha depois das chaves", func(t *testing.T) {
		s := startServer(t, srvOpts{password: "pw", keys: []ssh.PublicKey{good.PublicKey()}})
		op, _ := env(t, s, map[string]string{"PW": "pw"})
		tg := keyTarget(t, s, badPriv)
		tg.PasswordEnv = "PW"
		tr, err := Dial(bg, tg, op)
		if err != nil {
			t.Fatal(err)
		}
		tr.Close()
	})
}

func TestChangedKeyOfOtherTypeKeepsMismatchError(t *testing.T) {
	// O servidor só tem ECDSA; o known_hosts guarda uma ed25519 para ele. O retry com ed25519
	// falha em "no common algorithm", mas o usuário precisa ver que a chave não confere.
	s := startServer(t, srvOpts{password: "pw", ecdsaOnly: true})
	old, _ := newSigner(t)
	op, _ := env(t, s, map[string]string{"PW": "pw"})
	if err := os.WriteFile(op.KnownHostsPath, []byte(knownhosts.Line([]string{s.addr}, old.PublicKey())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tg := target(s)
	tg.PasswordEnv = "PW"
	_, err := Dial(bg, tg, op)
	var ke *knownhosts.KeyError
	if !errors.As(err, &ke) || len(ke.Want) == 0 || !strings.Contains(err.Error(), "key mismatch") {
		t.Fatalf("err = %v", err)
	}
}

func TestWriteTempIsPrivateUntilContentIsIn(t *testing.T) {
	type call struct {
		method, path string
		mode         uint32
		hasMode      bool
	}
	var mu sync.Mutex
	var calls []call
	hook := func(r *psftp.Request) error {
		mu.Lock()
		defer mu.Unlock()
		c := call{method: r.Method, path: r.Filepath}
		if r.AttrFlags().Permissions {
			c.mode, c.hasMode = r.Attributes().Mode&0o7777, true
		}
		calls = append(calls, c)
		return nil
	}
	for _, tc := range []struct {
		name  string
		mode  uint32
		final uint32
	}{{"mode explicito", 0o640, 0o640}, {"mode 0 restaura o padrão do servidor", 0, 0o644}} {
		t.Run(tc.name, func(t *testing.T) {
			calls = nil
			tr, _ := passwordTransport(t, srvOpts{onCmd: hook})
			defer tr.Close()
			if err := tr.Write(bg, "/a", strings.NewReader("x"), tc.mode); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			// esperado: Setstat 0600 no temporário, Setstat final no temporário, rename
			var modes []uint32
			for _, c := range calls {
				if c.method == "Setstat" && c.hasMode {
					if !strings.HasSuffix(c.path, ".deployer-tmp") {
						t.Fatalf("chmod fora do temporário: %+v", c)
					}
					modes = append(modes, c.mode)
				}
			}
			if len(modes) != 2 || modes[0] != 0o600 || modes[1] != tc.final {
				t.Fatalf("modos aplicados = %o, calls = %+v", modes, calls)
			}
			if last := calls[len(calls)-1]; last.method != "PosixRename" && last.method != "Rename" {
				t.Fatalf("o último passo deveria ser o rename: %+v", calls)
			}
		})
	}
}

func TestDialCancelledDuringHandshake(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { // aceita e fica calado: o handshake nunca termina
		c, err := ln.Accept()
		if err == nil {
			defer c.Close()
			io.Copy(io.Discard, c)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	h, _ := newSigner(t)
	s := &testServer{port: port, addr: ln.Addr().String(), host: h.PublicKey()}
	op, _ := env(t, s, nil)
	ctx, cancel := context.WithCancel(bg)
	time.AfterFunc(200*time.Millisecond, cancel)
	_, err = Dial(ctx, target(s), op)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

// Regressão: o retry de tipo de chave não pode disfarçar outra falha de "chave não confere".
func TestRetryFailureAfterKeyAcceptedIsNotMismatch(t *testing.T) {
	s := startServer(t, srvOpts{password: "pw", ecdsa: true})
	op, _ := env(t, s, map[string]string{"PW": "errada"})
	tg := target(s)
	tg.PasswordEnv = "PW"
	_, err := Dial(bg, tg, op)
	var ke *knownhosts.KeyError
	if err == nil || errors.As(err, &ke) || !strings.Contains(err.Error(), "unable to authenticate") {
		t.Fatalf("err = %v", err)
	}
}

func TestCancelOnRetryPathKeepsContextError(t *testing.T) {
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	// o cancelamento acontece na senha, que só é pedida na segunda tentativa (a do retry)
	s := startServer(t, srvOpts{password: "pw", ecdsa: true, onAuth: cancel})
	op, _ := env(t, s, map[string]string{"PW": "pw"})
	tg := target(s)
	tg.PasswordEnv = "PW"
	if _, err := Dial(ctx, tg, op); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestDuplicateSignersAreOfferedOnce(t *testing.T) {
	a, _ := newSigner(t)
	b, _ := newSigner(t)
	// o servidor guarda em cache o resultado da mesma chave, então a contagem se prova na lista
	ag := agent.NewKeyring()
	_, privA := newSigner(t)
	if err := ag.Add(agent.AddedKey{PrivateKey: privA}); err != nil {
		t.Fatal(err)
	}
	got, err := signerList([]ssh.Signer{a, a}, ag, []ssh.Signer{b, a})()
	if err != nil || len(got) != 3 { // a, chave do agente, b
		t.Fatalf("len = %d, %v", len(got), err)
	}
}

func TestRestrictIsBestEffortOnlyForServerDefaultMode(t *testing.T) {
	refuse := func(r *psftp.Request) error {
		if r.Method == "Setstat" {
			return errors.New("recusado")
		}
		return nil
	}
	t.Run("mode 0 segue com o padrão do servidor", func(t *testing.T) {
		tr, _ := passwordTransport(t, srvOpts{onCmd: refuse})
		defer tr.Close()
		if err := tr.Write(bg, "/a", strings.NewReader("x"), 0); err != nil {
			t.Fatal(err)
		}
		if i, err := tr.Stat(bg, "/a"); err != nil || i.Size != 1 {
			t.Fatalf("Stat = %+v, %v", i, err)
		}
	})
	t.Run("mode explícito é erro e não deixa temporário", func(t *testing.T) {
		tr, _ := passwordTransport(t, srvOpts{onCmd: refuse})
		defer tr.Close()
		if err := tr.Write(bg, "/a", strings.NewReader("x"), 0o640); err == nil {
			t.Fatal("deveria falhar")
		}
		if infos, err := tr.List(bg, "/", nil); err != nil || len(infos) != 0 {
			t.Fatalf("sobrou %v, %v", infos, err)
		}
	})
}

// C5: servidor que recusa o FSETSTAT do modo final (f.Chmod) mas aceita o SETSTAT pelo caminho.
// O hook recusa só a primeira tentativa de aplicar o modo final; a segunda (pelo caminho) precisa vir.
// O servidor em memória não guarda modos, então o teste confere os pedidos, não o Stat.
func TestWriteFinalChmodFallsBackToSetstat(t *testing.T) {
	var mu sync.Mutex
	tries := 0
	hook := func(r *psftp.Request) error {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "Setstat" && r.AttrFlags().Permissions && r.Attributes().Mode&0o7777 == 0o640 {
			if !strings.HasSuffix(r.Filepath, ".deployer-tmp") {
				t.Errorf("chmod fora do temporário: %s", r.Filepath)
			}
			if tries++; tries == 1 {
				return errors.New("fsetstat recusado")
			}
		}
		return nil
	}
	tr, _ := passwordTransport(t, srvOpts{onCmd: hook})
	defer tr.Close()
	if err := tr.Write(bg, "/a", strings.NewReader("x"), 0o640); err != nil {
		t.Fatalf("Write = %v", err)
	}
	if mu.Lock(); tries != 2 {
		t.Fatalf("tentativas do modo final = %d, quer 2", tries)
	}
	mu.Unlock()
}

// C3: sem Options.Warn, o aviso da chave pulada vai para Warnings() (que o --json recolhe), não para
// o stderr do processo; se a conexão falhar, ele vai na mensagem de erro.
func TestPassphraseWarningGoesToWarnings(t *testing.T) {
	signer, priv := newSigner(t)
	s := startServer(t, srvOpts{password: "pw", keys: []ssh.PublicKey{signer.PublicKey()}})
	tg := target(s)
	tg.Key = filepath.Join(t.TempDir(), "k")
	tg.PassphraseEnv = "PP"
	writeKey(t, tg.Key, priv, "frase-secreta")

	tg.PasswordEnv = "PW"
	op, _ := env(t, s, map[string]string{"PW": "pw"})
	op.Warn = nil
	tr, err := Dial(bg, tg, op)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	w, ok := tr.(interface{ Warnings() []string })
	if !ok || len(w.Warnings()) != 1 || !strings.Contains(w.Warnings()[0], tg.Key) {
		t.Fatalf("Warnings = %v (ok %v)", w, ok)
	}

	tg.PasswordEnv = ""
	if _, err := Dial(bg, tg, op); err == nil || !strings.Contains(err.Error(), "pede passphrase") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunRemote(t *testing.T) {
	var got []string
	tr, _ := passwordTransport(t, srvOpts{onExec: func(cmd string, o io.Writer) int {
		got = append(got, cmd)
		fmt.Fprint(o, "ok")
		if strings.Contains(cmd, "fail") {
			return 5
		}
		return 0
	}})
	r, ok := tr.(transport.Runner)
	if !ok {
		t.Fatal("cliente SFTP não implementa transport.Runner")
	}
	var out bytes.Buffer
	if code, err := r.Run(bg, "echo hi", &out, io.Discard); err != nil || code != 0 || out.String() != "ok" {
		t.Fatalf("%d %v %q", code, err, out.String())
	}
	if code, err := r.Run(bg, "fail", io.Discard, io.Discard); err != nil || code != 5 {
		t.Fatalf("%d %v", code, err)
	}
	if got[0] != "echo hi" {
		t.Fatalf("got %v", got)
	}
}

func TestRemoteCdQuotesPath(t *testing.T) {
	var got string
	tr, _ := passwordTransport(t, srvOpts{onExec: func(cmd string, _ io.Writer) int { got = cmd; return 0 }})
	ex := hooks.Remote(tr.(transport.Runner), "/srv/my app/it's")
	if _, err := ex(bg, "npm ci", io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got != `cd '/srv/my app/it'\''s' || exit 1; npm ci` {
		t.Fatal(got)
	}
}

// A trava de um servidor que não termina o arquivo não pode ir inteira para a memória, e pastas que se
// repetem sem fim não podem crescer a listagem para sempre.
func TestHostileServerLimits(t *testing.T) {
	s := startServer(t, srvOpts{password: "pw"})
	op, _ := env(t, s, map[string]string{"PW": "pw"})
	tg := target(s)
	tg.PasswordEnv = "PW"
	tr, err := Dial(bg, tg, op)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	if err := tr.Mkdir(bg, "/w"); err != nil {
		t.Fatal(err)
	}
	if err := tr.Write(bg, "/w/lock", strings.NewReader(strings.Repeat("x", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	rc, err := tr.(transport.HeadReader).ReadHead(bg, "/w/lock", 10)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(rc); len(b) != 10 {
		t.Errorf("ReadHead: %d bytes", len(b))
	}
	dir := "/w"
	for range 17 {
		dir += "/" + strings.Repeat("d", 250)
	}
	if err := tr.Mkdir(bg, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.List(bg, "/w", nil); err == nil || !strings.Contains(err.Error(), "4096 bytes") {
		t.Errorf("listagem funda: %v", err)
	}
}

type entry struct {
	bigInfo
	name string
	mode os.FileMode
}

func (e entry) Name() string      { return e.name }
func (e entry) Mode() os.FileMode { return e.mode }
func (e entry) IsDir() bool       { return e.mode.IsDir() }

// sameDir responde com as mesmas entradas a qualquer pasta.
type sameDir []os.FileInfo

func (d sameDir) Filelist(*psftp.Request) (psftp.ListerAt, error) { return d, nil }

func (d sameDir) ListAt(o []os.FileInfo, off int64) (int, error) {
	if off >= int64(len(d)) {
		return 0, io.EOF
	}
	return copy(o, d[off:]), nil
}

// Pasta cujo nome não faz o caminho crescer contém ela mesma, e o teto de profundidade nunca chegaria.
func TestListSkipsNamesThatGoNowhere(t *testing.T) {
	for _, bad := range []string{"", "x/.", "x/..", "//"} { // a biblioteca já tira "." e "..", e fica só com o fim do resto
		tr, _ := passwordTransport(t, srvOpts{list: sameDir{entry{name: bad, mode: os.ModeDir | 0o755}, entry{name: "ok", mode: 0o644}, entry{name: `a\b`, mode: 0o644}}})
		defer tr.Close()
		ctx, cancel := context.WithCancel(bg)
		defer cancel()
		n := 0
		is, err := tr.List(ctx, "/w", func(string, bool) bool {
			if n++; n > 100 {
				cancel()
			}
			return false
		})
		if err != nil || len(is) != 2 || is[0].Path != "ok" || is[1].Path != `a\b` {
			t.Errorf("%q: %d entradas em %d consultas, %v", bad, len(is), n, err)
		}
	}
}

// Servidor que lê os argumentos do symlink ao contrário cria o link no lugar errado: ele não pode sobrar.
func TestLinkSwappedArguments(t *testing.T) {
	c, _ := passwordTransport(t, srvOpts{onCmd: func(r *psftp.Request) error {
		if r.Method == "Symlink" {
			r.Filepath, r.Target = r.Target, r.Filepath
		}
		return nil
	}})
	if err := c.Mkdir(t.Context(), "/site"); err != nil {
		t.Fatal(err)
	}
	err := c.(transport.Linker).Link(t.Context(), "/fora", "/site/web")
	l, lerr := c.List(t.Context(), "/", nil)
	if err == nil || !strings.Contains(err.Error(), "ordem") || lerr != nil || len(l) != 1 {
		t.Errorf("%v; %v %v", err, l, lerr)
	}
}
