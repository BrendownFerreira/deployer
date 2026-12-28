package ftp

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/textproto"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/afero"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/contract"
)

var bg = context.Background()

type warner interface{ Warnings() []string }

func target(s *testSrv, mode string) *config.Target {
	return &config.Target{
		Type: "ftp", Host: "127.0.0.1", Port: s.port, User: testUser,
		PasswordEnv: "PW", TLS: mode, Concurrency: 3,
	}
}

func opts(s *testSrv) Options {
	return Options{
		Getenv:  func(k string) string { return map[string]string{"PW": testPass}[k] },
		RootCAs: s.caPool,
	}
}

func dial(t *testing.T, s *testSrv, mode string) transport.Transport {
	t.Helper()
	tr, err := Dial(bg, target(s, mode), opts(s))
	if err != nil {
		t.Fatalf("Dial(%s): %v", mode, err)
	}
	t.Cleanup(func() { tr.Close() })
	return tr
}

func warnings(tr transport.Transport) []string { return tr.(warner).Warnings() }

func hasWarning(tr transport.Transport, sub string) bool {
	for _, w := range warnings(tr) {
		if strings.Contains(w, sub) {
			return true
		}
	}
	return false
}

func newT(c srvCfg) func(t *testing.T) (transport.Transport, string) {
	return func(t *testing.T) (transport.Transport, string) {
		s := startServer(t, c)
		root, _ := s.root(t)
		mode := c.mode
		if mode == "" {
			mode = "none"
		}
		return dial(t, s, mode), root
	}
}

// O FTP não devolve o modo na listagem (o cliente não o expõe), então o readback do contrato
// é pulado; TestChmod* confere o SITE CHMOD no servidor.
func TestContract(t *testing.T) {
	for _, mode := range []string{"none", "explicit", "implicit"} {
		t.Run(mode, func(t *testing.T) {
			contract.RunWith(t, newT(srvCfg{mode: mode}), contract.Opts{SkipChmod: true})
		})
	}
	t.Run("sem MLST", func(t *testing.T) {
		contract.RunWith(t, newT(srvCfg{noMLST: true}), contract.Opts{SkipChmod: true})
	})
}

func TestTLSBadCertFails(t *testing.T) {
	for _, mode := range []string{"explicit", "implicit"} {
		t.Run(mode, func(t *testing.T) {
			s := startServer(t, srvCfg{mode: mode})
			o := opts(s)
			o.RootCAs = nil // sem a CA de teste: o certificado não é confiável
			tr, err := Dial(bg, target(s, mode), o)
			if err == nil {
				tr.Close()
				t.Fatal("Dial deveria falhar com certificado não confiável")
			}
			if !strings.Contains(err.Error(), "certificate") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestTLSNoneWarns(t *testing.T) {
	tr := dial(t, startServer(t, srvCfg{}), "none")
	if !hasWarning(tr, "tls none") {
		t.Fatalf("warnings = %v", warnings(tr))
	}
	tls := dial(t, startServer(t, srvCfg{mode: "explicit"}), "explicit")
	if len(warnings(tls)) != 0 {
		t.Fatalf("TLS não deveria avisar: %v", warnings(tls))
	}
}

func TestDialRejectsBadInput(t *testing.T) {
	s := startServer(t, srvCfg{})
	for name, mut := range map[string]func(*config.Target){
		"tls inválido": func(tg *config.Target) { tg.TLS = "talvez" },
		"sem host":     func(tg *config.Target) { tg.Host = "" },
		"sem user":     func(tg *config.Target) { tg.User = "" },
		"senha vazia":  func(tg *config.Target) { tg.PasswordEnv = "NAO_EXISTE" },
		"senha errada": func(tg *config.Target) { tg.PasswordEnv = "ERRADA" },
	} {
		t.Run(name, func(t *testing.T) {
			tg := target(s, "none")
			mut(tg)
			o := opts(s)
			o.Getenv = func(k string) string { return map[string]string{"PW": testPass, "ERRADA": "outra-senha-errada"}[k] }
			tr, err := Dial(bg, tg, o)
			if err == nil {
				tr.Close()
				t.Fatal("Dial deveria falhar")
			}
			for _, secret := range []string{testPass, "outra-senha-errada"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("erro vaza a senha: %v", err)
				}
			}
		})
	}
}

func TestDialPasswordForms(t *testing.T) {
	s := startServer(t, srvCfg{})
	f := filepath.Join(t.TempDir(), "senha")
	if err := os.WriteFile(f, []byte(testPass+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*config.Target){
		"texto":   func(tg *config.Target) { tg.Password = testPass },
		"arquivo": func(tg *config.Target) { tg.PasswordFile = f },
	} {
		tg := target(s, "none")
		tg.PasswordEnv = ""
		mut(tg)
		tr, err := Dial(bg, tg, opts(s))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		tr.Close()
	}
}

func TestRenameFallback(t *testing.T) {
	refuse := func(fs afero.Fs, _, new string) error {
		if _, err := fs.Stat(new); err == nil {
			return os.ErrExist
		}
		return nil
	}
	s := startServer(t, srvCfg{rename: refuse})
	root, real := s.root(t)
	tr := dial(t, s, "none")
	p := root + "/a.txt"
	for _, c := range []string{"primeiro, mais longo", "novo"} {
		if err := tr.Write(bg, p, strings.NewReader(c), 0); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(real, "a.txt")); err != nil || string(b) != "novo" {
		t.Fatalf("conteúdo = %q, %v", b, err)
	}
	if !hasWarning(tr, "rename não atômico: "+p) {
		t.Fatalf("warnings = %v", warnings(tr))
	}
	ents, _ := os.ReadDir(real)
	if len(ents) != 1 {
		t.Fatalf("sobrou lixo: %v", ents)
	}
}

func TestWriteCleansTempOnError(t *testing.T) {
	s := startServer(t, srvCfg{})
	root, real := s.root(t)
	tr := dial(t, s, "none")
	p := root + "/a.txt"
	if err := tr.Write(bg, p, strings.NewReader("antigo"), 0); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	r := io.MultiReader(strings.NewReader("meio"), errReader{boom})
	if err := tr.Write(bg, p, r, 0); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(real, "a.txt")); string(b) != "antigo" {
		t.Fatalf("destino foi tocado: %q", b)
	}
	ents, _ := os.ReadDir(real)
	if len(ents) != 1 {
		t.Fatalf("temporário sobrou: %v", ents)
	}
	// a conexão continua utilizável depois da falha
	if err := tr.Write(bg, p, strings.NewReader("ok"), 0); err != nil {
		t.Fatal(err)
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func TestWriteTempNameIsUnpredictable(t *testing.T) {
	s := startServer(t, srvCfg{})
	root, _ := s.root(t)
	tr := dial(t, s, "none")
	var seen []string
	s.fs.setRename(func(_ afero.Fs, old, _ string) error { seen = append(seen, old); return nil })
	for range 2 {
		if err := tr.Write(bg, root+"/a", strings.NewReader("x"), 0); err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != 2 || seen[0] == seen[1] {
		t.Fatalf("temporários = %v", seen)
	}
	for _, n := range seen {
		if !strings.HasSuffix(n, ".deployer-tmp") || !strings.Contains(n, "a.") {
			t.Fatalf("nome fora do padrão: %s", n)
		}
	}
}

func TestChmodAppliedOnWrite(t *testing.T) {
	s := startServer(t, srvCfg{})
	root, _ := s.root(t)
	tr := dial(t, s, "none")
	if !tr.Caps().Chmod {
		t.Fatal("Caps.Chmod deveria começar true")
	}
	if err := tr.Write(bg, root+"/a", strings.NewReader("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	calls := s.fs.chmodCalls()
	if len(calls) != 1 || calls[0].mode != 0o640 || !strings.HasSuffix(calls[0].name, ".deployer-tmp") {
		t.Fatalf("chmods = %v (deveria agir no temporário, antes do rename)", calls)
	}
	// mode 0 = padrão do servidor: nenhum SITE CHMOD
	if err := tr.Write(bg, root+"/b", strings.NewReader("x"), 0); err != nil {
		t.Fatal(err)
	}
	if n := len(s.fs.chmodCalls()); n != 1 {
		t.Fatalf("mode 0 não deveria chamar chmod: %d chamadas", n)
	}
	if err := tr.Chmod(bg, root+"/a", 0o600); err != nil {
		t.Fatal(err)
	}
	if c := s.fs.chmodCalls(); len(c) != 2 || c[1].mode != 0o600 || !strings.HasSuffix(c[1].name, "/a") {
		t.Fatalf("chmods = %v", c)
	}
}

func TestChmodRefusedDisablesOnceAndWarnsOnce(t *testing.T) {
	s := startServer(t, srvCfg{noSite: true})
	root, real := s.root(t)
	tr := dial(t, s, "none")
	for _, n := range []string{"a", "b"} {
		if err := tr.Write(bg, root+"/"+n, strings.NewReader("x"), 0o640); err != nil {
			t.Fatalf("Write não deveria falhar por chmod recusado: %v", err)
		}
		if _, err := os.Stat(filepath.Join(real, n)); err != nil {
			t.Fatal(err)
		}
	}
	if tr.Caps().Chmod {
		t.Fatal("Caps.Chmod deveria virar false")
	}
	if err := tr.Chmod(bg, root+"/a", 0o600); !errors.Is(err, transport.ErrUnsupported) {
		t.Fatalf("Chmod = %v", err)
	}
	n := 0
	for _, w := range warnings(tr) {
		if strings.Contains(w, "SITE CHMOD") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("aviso deveria sair uma vez, saiu %d: %v", n, warnings(tr))
	}
}

func TestCapsMTime(t *testing.T) {
	for _, noMLST := range []bool{false, true} {
		s := startServer(t, srvCfg{noMLST: noMLST})
		root, _ := s.root(t)
		tr := dial(t, s, "none")
		if tr.Caps().MTime == noMLST {
			t.Fatalf("noMLST=%v: Caps.MTime = %v", noMLST, tr.Caps().MTime)
		}
		if err := tr.Write(bg, root+"/a", strings.NewReader("x"), 0); err != nil {
			t.Fatal(err)
		}
		infos, err := tr.List(bg, root, nil)
		if err != nil || len(infos) != 1 {
			t.Fatalf("List = %v, %v", infos, err)
		}
		if infos[0].HasMTime == noMLST || (!noMLST && time.Since(infos[0].MTime) > time.Minute) {
			t.Fatalf("noMLST=%v: %+v", noMLST, infos[0])
		}
		st, err := tr.Stat(bg, root+"/a")
		if err != nil || st.HasMTime == noMLST || st.Size != 1 {
			t.Fatalf("Stat = %+v, %v", st, err)
		}
	}
}

func TestHomeUnsupportedAndReadMissing(t *testing.T) {
	s := startServer(t, srvCfg{})
	root, _ := s.root(t)
	tr := dial(t, s, "none")
	if _, err := tr.Home(bg); !errors.Is(err, transport.ErrUnsupported) {
		t.Fatalf("Home = %v", err)
	}
	if _, err := tr.Read(bg, root+"/nada"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Read = %v", err)
	}
}

func TestPoolBoundedAndReused(t *testing.T) {
	s := startServer(t, srvCfg{})
	root, _ := s.root(t)
	tr := dial(t, s, "none") // Concurrency 3
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- tr.Write(bg, root+"/f"+string(rune('a'+i)), strings.NewReader("x"), 0)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := s.connect.Load(); n > 4 {
		t.Fatalf("o pool abriu %d conexões, limite 3 e a da trava", n)
	}
	if got, _ := tr.List(bg, root, nil); len(got) != 20 {
		t.Fatalf("listou %d", len(got))
	}
}

func TestReadHoldsOneConnectionUntilClosed(t *testing.T) {
	s := startServer(t, srvCfg{})
	root, _ := s.root(t)
	tr := dial(t, s, "none")
	if err := tr.Write(bg, root+"/a", strings.NewReader("conteúdo"), 0); err != nil {
		t.Fatal(err)
	}
	// fechar sem ler tudo não pode deixar a conexão em estado ruim para o próximo uso
	rc, err := tr.Read(bg, root+"/a")
	if err != nil {
		t.Fatal(err)
	}
	rc.Read(make([]byte, 2))
	rc.Close()
	for range 3 {
		rc, err := tr.Read(bg, root+"/a")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		if string(b) != "conteúdo" {
			t.Fatalf("got %q", b)
		}
	}
}

func TestCanceledContext(t *testing.T) {
	s := startServer(t, srvCfg{})
	root, _ := s.root(t)
	tr := dial(t, s, "none")
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if err := tr.Write(ctx, root+"/a", strings.NewReader("x"), 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("Write = %v", err)
	}
	if _, err := tr.List(ctx, root, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("List = %v", err)
	}
	if _, err := tr.Stat(ctx, root); !errors.Is(err, context.Canceled) {
		t.Fatalf("Stat = %v", err)
	}
}

func TestChmodOverTLS(t *testing.T) {
	for _, mode := range []string{"explicit", "implicit"} {
		t.Run(mode, func(t *testing.T) {
			s := startServer(t, srvCfg{mode: mode})
			root, _ := s.root(t)
			tr := dial(t, s, mode)
			if err := tr.Write(bg, root+"/a", strings.NewReader("x"), 0o750); err != nil {
				t.Fatal(err)
			}
			if c := s.fs.chmodCalls(); len(c) != 1 || c[0].mode != 0o750 {
				t.Fatalf("chmods = %v", c)
			}
		})
	}
}

func TestPathWithControlCharsRejected(t *testing.T) {
	s := startServer(t, srvCfg{})
	root, real := s.root(t)
	tr := dial(t, s, "none")
	if err := tr.Write(bg, root+"/victim", strings.NewReader("v"), 0); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		root + "/a\r\nDELE " + root + "/victim",
		root + "/a\nDELE " + root + "/victim",
		root + "/a\x00b",
	} {
		calls := map[string]error{
			"Stat":   func() error { _, err := tr.Stat(bg, bad); return err }(),
			"List":   func() error { _, err := tr.List(bg, bad, nil); return err }(),
			"Read":   func() error { _, err := tr.Read(bg, bad); return err }(),
			"Write":  tr.Write(bg, bad, strings.NewReader("x"), 0o644),
			"Chmod":  tr.Chmod(bg, bad, 0o644),
			"Mkdir":  tr.Mkdir(bg, bad),
			"Remove": tr.Remove(bg, bad),
		}
		for name, err := range calls {
			if err == nil || !strings.Contains(err.Error(), "caractere de controle") {
				t.Fatalf("%s(%q) = %v, queria erro de caractere de controle", name, bad, err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(real, "victim")); err != nil {
		t.Fatalf("victim sumiu: %v", err)
	}
	// o transporte continua em sincronia depois das recusas
	if err := tr.Chmod(bg, root+"/victim", 0o644); err != nil {
		t.Fatal(err)
	}
}

// A sessão SITE também se defende sozinha, caso a checagem do transporte seja contornada.
func TestSiteSessionRejectsInjection(t *testing.T) {
	s := startServer(t, srvCfg{})
	root, real := s.root(t)
	tr := dial(t, s, "none")
	if err := tr.Write(bg, root+"/victim", strings.NewReader("v"), 0); err != nil {
		t.Fatal(err)
	}
	site := tr.(*client).site
	err := site.chmod(bg, root+"/a\r\nDELE "+root+"/victim", 0o644)
	if err == nil || !strings.Contains(err.Error(), "caractere de controle") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(real, "victim")); err != nil {
		t.Fatalf("victim sumiu: %v", err)
	}
	if err := site.chmod(bg, root+"/victim", 0o644); err != nil {
		t.Fatalf("sessão desincronizada: %v", err)
	}
}

func TestSiteSessionUnavailableDegradesChmod(t *testing.T) {
	s := startServer(t, srvCfg{})
	root, real := s.root(t)
	tr := dial(t, s, "none")
	tr.(*client).site.dial = func(context.Context) (*textproto.Conn, error) {
		return nil, &textproto.Error{Code: 421, Msg: "too many connections"}
	}
	for _, n := range []string{"a", "b"} {
		if err := tr.Write(bg, root+"/"+n, strings.NewReader("x"), 0o640); err != nil {
			t.Fatalf("Write deveria seguir sem chmod: %v", err)
		}
		if _, err := os.Stat(filepath.Join(real, n)); err != nil {
			t.Fatal(err)
		}
	}
	if tr.Caps().Chmod {
		t.Fatal("Caps.Chmod deveria virar false")
	}
	if err := tr.Chmod(bg, root+"/a", 0o600); !errors.Is(err, transport.ErrUnsupported) {
		t.Fatalf("Chmod = %v", err)
	}
	n := 0
	for _, w := range warnings(tr) {
		if strings.Contains(w, "SITE CHMOD") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("aviso deveria sair uma vez, saiu %d: %v", n, warnings(tr))
	}
}

func TestSiteSessionUnavailableOnDirectChmod(t *testing.T) {
	s := startServer(t, srvCfg{})
	root, _ := s.root(t)
	tr := dial(t, s, "none")
	if err := tr.Write(bg, root+"/a", strings.NewReader("x"), 0); err != nil {
		t.Fatal(err)
	}
	tr.(*client).site.dial = func(context.Context) (*textproto.Conn, error) {
		return nil, &textproto.Error{Code: 421, Msg: "too many connections"}
	}
	if err := tr.Chmod(bg, root+"/a", 0o600); !errors.Is(err, transport.ErrUnsupported) || tr.Caps().Chmod {
		t.Fatalf("Chmod = %v, caps %+v", err, tr.Caps())
	}
}

// Só uma resposta 4xx (limite temporário) degrada o chmod; falha de TLS, login recusado (5xx)
// ou rede deixam o envio falhar, para que um modo restritivo nunca se perca em silêncio.
func TestSiteSessionFailuresDoNotFailOpen(t *testing.T) {
	cases := map[string]struct {
		mode string
		dial func(s *testSrv) func(context.Context) (*textproto.Conn, error)
	}{
		"certificado inválido": {"explicit", func(s *testSrv) func(context.Context) (*textproto.Conn, error) {
			// sem a CA de teste: o certificado do servidor não é confiável
			return newSiteDial(net.JoinHostPort("127.0.0.1", strconv.Itoa(s.port)), "explicit", testUser, testPass,
				&tls.Config{ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12}, time.Minute)
		}},
		"login recusado 530": {"none", func(s *testSrv) func(context.Context) (*textproto.Conn, error) {
			return newSiteDial(net.JoinHostPort("127.0.0.1", strconv.Itoa(s.port)), "none", testUser, "senha-errada", nil, time.Minute)
		}},
		"erro de rede": {"none", func(*testSrv) func(context.Context) (*textproto.Conn, error) {
			return func(context.Context) (*textproto.Conn, error) { return nil, errors.New("connection refused") }
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := startServer(t, srvCfg{mode: c.mode})
			root, _ := s.root(t)
			tr := dial(t, s, c.mode)
			tr.(*client).site.dial = c.dial(s)
			if err := tr.Write(bg, root+"/a", strings.NewReader("x"), 0o600); err == nil {
				t.Fatal("Write com modo deveria falhar")
			}
			if !tr.Caps().Chmod {
				t.Fatal("Caps.Chmod não deveria desligar")
			}
			if err := tr.Chmod(bg, root+"/a", 0o600); err == nil || errors.Is(err, transport.ErrUnsupported) {
				t.Fatalf("Chmod = %v", err)
			}
			if hasWarning(tr, "SITE CHMOD") {
				t.Fatalf("warnings = %v", warnings(tr))
			}
		})
	}
}

func TestSiteSession4xxOnLoginDegrades(t *testing.T) {
	s := startServer(t, srvCfg{})
	root, _ := s.root(t)
	tr := dial(t, s, "none")
	tr.(*client).site.dial = func(context.Context) (*textproto.Conn, error) {
		return nil, &textproto.Error{Code: 450, Msg: "limite temporário"}
	}
	if err := tr.Write(bg, root+"/a", strings.NewReader("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	if tr.Caps().Chmod {
		t.Fatal("Caps.Chmod deveria desligar")
	}
}

func TestDialRequiresPort(t *testing.T) {
	s := startServer(t, srvCfg{})
	tg := target(s, "none")
	tg.Port = 0
	if tr, err := Dial(bg, tg, opts(s)); err == nil {
		tr.Close()
		t.Fatal("Dial sem porta deveria falhar")
	}
}

// Pastas que se repetem sem fim não podem crescer a listagem para sempre.
func TestListDepthLimit(t *testing.T) {
	s := startServer(t, srvCfg{mode: "none"})
	s.fs.Fs = afero.NewMemMapFs() // o disco do Linux não aceita um caminho desse tamanho
	// o último nome passa do teto sem que o comando que o listaria passe do limite de linha do servidor de teste
	dir := "/w"
	for _, n := range []int{1000, 1000, 1000, 1100} {
		dir += "/" + strings.Repeat("d", n)
	}
	if err := s.fs.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := dial(t, s, "none").List(bg, "/w", nil); err == nil || !strings.Contains(err.Error(), "4096 bytes") {
		t.Errorf("listagem funda: %v", err)
	}
}

// Pasta cujo nome não faz o caminho crescer contém ela mesma, e o teto de profundidade nunca chegaria.
func TestListSkipsNamesThatGoNowhere(t *testing.T) {
	const file, dir = "-rw-r--r-- 1 u u 3 Jan 01 2026 ", "drwxr-xr-x 1 u u 0 Jan 01 2026 "
	for _, bad := range []string{"", ".", "..", "/", "x/.."} {
		body := dir + bad + "\r\n" + file + "ok\r\n" + file + "a\\b\r\n"
		s := &testSrv{port: scripted(t, map[string]string{"/w": body, "/": body})}
		tr, err := Dial(bg, target(s, "none"), opts(s))
		if err != nil {
			t.Fatal(err)
		}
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
