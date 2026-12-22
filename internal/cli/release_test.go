package cli

// Ponta a ponta das releases contra um "servidor" numa pasta, com shell e git de verdade.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/local"
)

type shRunner struct {
	transport.Transport
	bash string
}

func (s shRunner) Run(ctx context.Context, cmd string, stdout, stderr io.Writer) (int, error) {
	c := exec.CommandContext(ctx, s.bash, "-c", cmd)
	c.Stdout, c.Stderr = stdout, stderr
	c.Env = append(os.Environ(), "MSYS=winsymlinks:nativestrict")
	if err := c.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode(), nil
		}
		return -1, err
	}
	return 0, nil
}

func findBash(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "darwin" {
		t.Skip("releases pede coreutils GNU")
	}
	p := "bash"
	if runtime.GOOS == "windows" { // o bash do PATH pode ser o do WSL
		p = filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe")
	}
	if _, err := exec.LookPath(p); err != nil {
		t.Skip("sem bash")
	}
	return p
}

type rfx struct {
	t              *testing.T
	proj, srv, cfg string
	bash           string
	now            time.Time
	status         int // o que a fumaça recebe
	env            Env
}

func (f *rfx) write(root, rel, content string) {
	f.t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *rfx) read(rel string) string {
	b, err := os.ReadFile(filepath.Join(f.srv, filepath.FromSlash(rel)))
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

func (f *rfx) git(args ...string) {
	f.t.Helper()
	all := append([]string{"-C", f.proj, "-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "-c", "core.autocrlf=false"}, args...)
	if out, err := exec.Command("git", all...).CombinedOutput(); err != nil {
		f.t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func (f *rfx) commit(rel, content string) {
	f.write(f.proj, rel, content)
	f.git("add", "-A")
	f.git("commit", "-qm", "x")
}

// run executa o deployer um minuto depois do anterior, com terminal e a resposta dada.
func (f *rfx) run(stdin string, args ...string) (int, string) {
	f.t.Helper()
	f.now = f.now.Add(time.Minute)
	now := f.now
	env := f.env
	env.IsTTY, env.Getenv, env.Now = func() bool { return true }, os.Getenv, func() time.Time { return now }
	var out bytes.Buffer
	code := MainEnv(append(args, "-c", f.cfg), strings.NewReader(stdin), &out, &out, env)
	return code, out.String()
}

func (f *rfx) ok(stdin string, args ...string) string {
	f.t.Helper()
	code, out := f.run(stdin, args...)
	if code != 0 {
		f.t.Fatalf("%v: código %d\n%s", args, code, out)
	}
	return out
}

func (f *rfx) fails(stdin, want string, args ...string) string {
	f.t.Helper()
	code, out := f.run(stdin, args...)
	if code == 0 || !strings.Contains(out, want) {
		f.t.Fatalf("%v: código %d, esperava falha com %q\n%s", args, code, want, out)
	}
	return out
}

func (f *rfx) current() string { return strings.TrimSpace(f.read("current/REVISION")) }

func newReleaseFx(t *testing.T) *rfx {
	t.Helper()
	bash := findBash(t)
	state := t.TempDir()
	t.Setenv("LOCALAPPDATA", state)
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("XDG_CACHE_HOME", state)
	f := &rfx{t: t, bash: bash, proj: t.TempDir(), srv: t.TempDir(), status: 200, now: time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)}
	srvURL := filepath.ToSlash(f.srv)

	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// como o app: a revisão vem da release ativa; uma release com o arquivo "quebrado" responde 500
		if _, err := os.Stat(filepath.Join(f.srv, "current", "quebrado")); err == nil {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("X-Release", f.current())
		w.WriteHeader(f.status)
	}))
	t.Cleanup(web.Close)

	f.git("init", "-q", "-b", "main")
	f.write(f.proj, ".gitignore", ".env\n/build/\n")
	f.write(f.proj, ".env.example", "APP_KEY=\nAPP_ENV=production\nDB_PASSWORD=\n")
	f.write(f.proj, "app.txt", "um\n")
	f.write(f.proj, "storage/.gitignore", "*\n!.gitignore\n")
	f.write(f.proj, "build/app.js", "js\n")
	cfg := map[string]any{"targets": map[string]any{"prod": map[string]any{
		"type": "sftp", "host": "h.example", "user": "u", "path": srvURL, "state_dir": filepath.ToSlash(t.TempDir()),
		"git": map[string]any{"branch": "main", "include": []string{"build"}},
		"hooks": map[string]any{
			"local": map[string]any{"test": []string{"git rev-parse HEAD"}},
			"remote": map[string]any{
				"after":     []string{"test ! -f falha-no-servidor", "echo built > built.txt"},
				"activated": []string{"echo ativada >> activated.log"},
				"rollback":  []string{"echo preparada >> rollback.log"},
				"undo":      []string{"echo desfeito >> ../../undo.log"},
			},
		},
		"releases": map[string]any{
			"keep": 3, "revision_file": "REVISION", "shared": []string{".env", "storage"}, "dirs": []string{"storage/logs"},
			"links": map[string]string{"public_html": "current/public"}, "tries": 2, "interval_seconds": 0,
			"checks": []map[string]string{{"url": web.URL + "/up", "release_header": "X-Release"}, {"url": web.URL + "/?_={release}"}},
			"env":    map[string]any{"template": ".env.example", "keep": []string{"APP_KEY"}, "generate": []string{"APP_KEY"}},
		},
	}}}
	data, _ := json.MarshalIndent(cfg, "", "  ")
	f.cfg = filepath.Join(f.proj, "deployer.json")
	f.write(f.proj, "deployer.json", string(data))
	f.git("add", "-A")
	f.git("commit", "-qm", "inicio")

	f.env = Env{Connect: func(context.Context, *config.Target, bool) (transport.Transport, error) {
		return shRunner{Transport: local.New(4), bash: bash}, nil
	}}
	f.ok("", "trust")
	// a pasta de verdade da hospedagem, que a primeira ativação tem de guardar
	f.write(f.srv, "public_html/antigo.html", "velho\n")
	return f
}

func TestReleaseEndToEnd(t *testing.T) {
	f := newReleaseFx(t)

	f.fails("", "rode deployer setup", "push", "prod")
	f.ok("", "setup", "prod")
	env := f.read("shared/.env")
	if !strings.Contains(env, "APP_KEY=base64:") {
		t.Fatalf("setup sem APP_KEY: %s", env)
	}
	key := strings.SplitN(env, "\n", 2)[0]

	// chave que falta no servidor para o deploy antes de enviar qualquer coisa
	f.write(f.srv, "shared/.env", key+"\nAPP_ENV=production\nSOBRA=segredo-do-servidor\n")
	out := f.fails("", "não bate", "push", "prod", "--yes")
	if !strings.Contains(out, "faltam no servidor: DB_PASSWORD") || strings.Contains(out, "segredo-do-servidor") {
		t.Fatal(out)
	}
	if _, err := os.Stat(filepath.Join(f.srv, "source", "app.txt")); err == nil {
		t.Fatal("enviou antes de conferir o .env")
	}

	// --send-env: "N" não grava; "s" grava, sem mexer na APP_KEY nem mostrar valores
	f.write(f.proj, ".env", "APP_KEY=base64:local\nDB_PASSWORD=segredo-local\nAPP_ENV=local\n")
	f.fails("n\n", "nada foi gravado", "push", "prod", "--send-env", "--yes")
	if strings.Contains(f.read("shared/.env"), "segredo-local") {
		t.Fatal("gravou sem confirmação")
	}
	out = f.ok("s\n", "push", "prod", "--send-env", "--yes")
	env = f.read("shared/.env")
	if env != key+"\nAPP_ENV=production\nDB_PASSWORD=segredo-local\n" || strings.Contains(out, "segredo") {
		t.Fatalf("env=%q\n%s", env, out)
	}

	first := f.current()
	if !idLike(first) || f.read("current/app.txt") != "um\n" || f.read("current/build/app.js") != "js\n" || f.read("current/built.txt") != "built\n" {
		t.Fatalf("release %q\n%s", first, out)
	}
	if f.read("current/.env") != env || f.read("public_html.antes-"+first+"/antigo.html") != "velho\n" {
		t.Fatal("link do .env ou guarda do public_html")
	}
	if !strings.Contains(f.read("deploys.log"), first+" ") || f.read("current/activated.log") != "ativada\n" {
		t.Fatal(f.read("deploys.log"))
	}

	// árvore suja e ramo errado não publicam
	f.write(f.proj, "novo.txt", "x")
	f.fails("", "não commitadas", "push", "prod", "--yes")
	os.Remove(filepath.Join(f.proj, "novo.txt"))
	f.git("switch", "-qc", "outro")
	f.fails("", `publica "main"`, "push", "prod", "--yes")
	f.git("switch", "-q", "main")

	// falha no meio (passo no servidor): current não muda
	f.commit("falha-no-servidor", "x")
	f.fails("", "current inalterado", "push", "prod", "--yes")
	if f.current() != first {
		t.Fatal("current mudou")
	}
	if st := f.ok("", "status", "prod"); !strings.Contains(st, ".falhou") {
		t.Fatal(st)
	}
	os.Remove(filepath.Join(f.proj, "falha-no-servidor"))

	f.commit("app.txt", "dois\n")
	f.ok("", "push", "prod", "--yes")
	second := f.current()
	if second == first || f.read("current/app.txt") != "dois\n" {
		t.Fatal("segundo deploy")
	}
	if st := f.ok("", "status", "prod"); strings.Contains(st, ".falhou") || strings.Contains(st, "falha-no-servidor") {
		t.Fatal("a poda não levou a release falha\n" + st)
	}
	if _, err := os.Stat(filepath.Join(f.srv, "source", "falha-no-servidor")); err == nil {
		t.Fatal("o espelho guardou arquivo apagado no commit")
	}

	// fumaça falhou: volta sozinho
	f.commit("quebrado", "x")
	f.fails("", "voltei para a release "+second, "push", "prod", "--yes")
	if f.current() != second || !strings.Contains(f.read("deploys.log"), "rollback") || !strings.Contains(f.read("current/rollback.log"), "preparada") {
		t.Fatal("volta automática")
	}
	os.Remove(filepath.Join(f.proj, "quebrado"))
	f.commit("app.txt", "tres\n")

	// volta à mão: pede confirmação; --undo roda na atual
	f.fails("n\n", "cancelado", "rollback", "prod")
	f.ok("", "rollback", "prod", "--yes", "--undo")
	if f.current() != first || f.read("undo.log") != "desfeito\n" {
		t.Fatalf("current=%s undo=%s", f.current(), f.read("undo.log"))
	}
	f.fails("", "nenhuma release anterior", "rollback", "prod", "--yes")
}

func TestReleaseFirstDeploySmokeFailureStaysActive(t *testing.T) {
	f := newReleaseFx(t)
	f.ok("", "setup", "prod")
	f.write(f.srv, "shared/.env", "APP_KEY=base64:x\nAPP_ENV=production\nDB_PASSWORD=a\n")
	f.status = 500
	f.fails("", "a volta automática também falhou", "push", "prod", "--yes")
	if !idLike(f.current()) {
		t.Fatal("a release devia seguir ativa")
	}
}

func idLike(s string) bool { return len(s) == 15 && s[8] == '-' }
