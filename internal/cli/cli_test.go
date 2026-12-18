package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Br3n0k/deployer/internal/buildinfo"
	"github.com/Br3n0k/deployer/internal/config"
	"github.com/Br3n0k/deployer/internal/state"
)

type fx struct{ src, dst, stateDir, cfg string }

// setup cria origem, destino e estado em pastas temporárias e isola o ambiente do usuário.
func setup(t *testing.T, mutate func(cfg map[string]any, target map[string]any)) fx {
	t.Helper()
	tmp := t.TempDir()
	for _, k := range []string{"LOCALAPPDATA", "XDG_STATE_HOME", "XDG_CACHE_HOME", "HOME", "USERPROFILE"} {
		t.Setenv(k, tmp)
	}
	f := fx{src: filepath.Join(tmp, "src"), dst: filepath.ToSlash(filepath.Join(tmp, "dst")), stateDir: filepath.ToSlash(filepath.Join(tmp, "state"))}
	if err := os.MkdirAll(f.src, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.src, "a.txt"), "hello")
	target := map[string]any{"type": "local", "path": f.dst, "state_dir": f.stateDir}
	cfg := map[string]any{"targets": map[string]any{"local": target}}
	if mutate != nil {
		mutate(cfg, target)
	}
	b, _ := json.Marshal(cfg)
	f.cfg = filepath.Join(f.src, "deployer.json")
	write(t, f.cfg, string(b))
	return f
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, tty bool, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	env := Env{IsTTY: func() bool { return tty }, Getenv: os.Getenv, Now: time.Now}
	code := MainEnv(args, strings.NewReader(""), &out, &errb, env)
	return code, out.String(), errb.String()
}

func jsonOf(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("stdout não é um objeto JSON: %v\n%s", err, s)
	}
	return m
}

func planList(t *testing.T, m map[string]any, key string) []string {
	t.Helper()
	var out []string
	for _, v := range m["plan"].(map[string]any)[key].([]any) {
		out = append(out, v.(string))
	}
	return out
}

func TestPlanJSON(t *testing.T) {
	f := setup(t, nil)
	code, out, errs := run(t, false, "plan", "local", "--json", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	m := jsonOf(t, out)
	if m["format"] != float64(1) || m["command"] != "plan" || m["result"] != nil {
		t.Fatalf("json inesperado: %s", out)
	}
	if !slices.Contains(planList(t, m, "upload"), "a.txt") {
		t.Fatalf("upload sem a.txt: %s", out)
	}
}

func TestPushYes(t *testing.T) {
	f := setup(t, nil)
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	if b, err := os.ReadFile(filepath.Join(f.dst, "a.txt")); err != nil || string(b) != "hello" {
		t.Fatalf("destino: %q, %v", b, err)
	}
	code, out, errs := run(t, false, "plan", "local", "--json", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	if up := planList(t, jsonOf(t, out), "upload"); len(up) != 0 {
		t.Fatalf("segundo plano ainda envia %v", up)
	}
}

func TestPushNoTTYNoYes(t *testing.T) {
	f := setup(t, nil)
	code, _, errs := run(t, false, "push", "local", "-c", f.cfg)
	if code != 1 || !strings.Contains(errs, "--yes") {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(f.dst, "a.txt")); err == nil {
		t.Fatal("nada devia ser enviado sem confirmação")
	}
}

func TestPushExitCodeLocked(t *testing.T) {
	f := setup(t, nil)
	cfg, err := config.Load(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	tg, _ := cfg.Target("local")
	li, _ := json.Marshal(state.LockInfo{Host: "outra-maquina", PID: 4242, Time: time.Now().UTC(), Token: "x"})
	write(t, filepath.Join(f.stateDir, state.TargetID(tg), "lock"), string(li))
	code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg)
	if code != 3 || !strings.Contains(errs, "alvo em uso por outra-maquina (pid 4242) desde") {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
}

func TestValidateBad(t *testing.T) {
	f := setup(t, func(cfg, _ map[string]any) { cfg["campo_inexistente"] = true })
	if code, _, errs := run(t, false, "validate", "-c", f.cfg); code != 2 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	if code, _, _ := run(t, false, "plan", "local", "-c", f.cfg); code != 2 {
		t.Fatalf("plan com config inválida: código %d", code)
	}
}

func TestInitNoOverwrite(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "deployer.json")
	if code, _, errs := run(t, false, "init", "-c", p); code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	if code, _, errs := run(t, false, "validate", "-c", p); code != 0 {
		t.Fatalf("o exemplo não valida: %d %s", code, errs)
	}
	write(t, p, "meu")
	code, _, errs := run(t, false, "init", "-c", p)
	if code != 1 || !strings.Contains(errs, "--force") {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	if b, _ := os.ReadFile(p); string(b) != "meu" {
		t.Fatal("init sobrescreveu o arquivo")
	}
	if code, _, _ := run(t, false, "init", "--force", "-c", p); code != 0 {
		t.Fatalf("init --force: código %d", code)
	}
}

func TestExplain(t *testing.T) {
	f := setup(t, func(cfg, _ map[string]any) {
		cfg["permissions"] = map[string]any{"preset": "laravel"}
		cfg["exclude"] = []string{"*.log"}
	})
	code, out, errs := run(t, false, "explain", "artisan", "-c", f.cfg)
	if code != 0 || !strings.Contains(out, "0755") || !strings.Contains(out, "preset:laravel") || !strings.Contains(out, "incluído") {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
	_, out, _ = run(t, false, "explain", "x.log", "-c", f.cfg)
	if !strings.Contains(out, `excluído por "*.log"`) {
		t.Fatalf("saída: %s", out)
	}
}

func TestVersion(t *testing.T) {
	code, out, _ := run(t, false, "version")
	if code != 0 || strings.TrimSpace(out) != buildinfo.String() {
		t.Fatalf("código %d, saída %q", code, out)
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"naoexiste"}} {
		if code, _, errs := run(t, false, args...); code != 2 || !strings.Contains(errs, "uso") {
			t.Fatalf("%v: código %d, stderr %q", args, code, errs)
		}
	}
}

// R-listing: o estado dentro do destino e os *.deployer-tmp nunca entram na listagem,
// senão o --mirror os apagaria.
func TestMirrorKeepsStateAndTmp(t *testing.T) {
	f := setup(t, nil)
	st := f.dst + "/.deployer-state"
	f = reconf(t, f, func(target map[string]any) { target["state_dir"] = st })
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	write(t, filepath.Join(f.dst, "sobra.deployer-tmp"), "x")
	write(t, filepath.Join(f.dst, "estrangeiro.txt"), "x")
	code, out, errs := run(t, false, "push", "local", "--mirror", "--dry-run", "--json", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	del := planList(t, jsonOf(t, out), "delete")
	if !slices.Equal(del, []string{"estrangeiro.txt"}) {
		t.Fatalf("delete = %v", del)
	}
	if rd := planList(t, jsonOf(t, out), "remove_dir"); len(rd) != 0 {
		t.Fatalf("remove_dir = %v", rd)
	}
	// o push de verdade também preserva o estado
	if code, _, errs := run(t, false, "push", "local", "--mirror", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	if m, _ := filepath.Glob(filepath.Join(filepath.FromSlash(st), "*", "manifest-*.json")); len(m) == 0 {
		t.Fatal("manifesto sumiu")
	}
}

func reconf(t *testing.T, f fx, mutate func(target map[string]any)) fx {
	t.Helper()
	b, _ := os.ReadFile(f.cfg)
	var cfg map[string]any
	_ = json.Unmarshal(b, &cfg)
	mutate(cfg["targets"].(map[string]any)["local"].(map[string]any))
	b, _ = json.Marshal(cfg)
	write(t, f.cfg, string(b))
	return f
}

func TestPushConfirmAndJSONError(t *testing.T) {
	f := setup(t, nil)
	var out, errb bytes.Buffer
	env := Env{IsTTY: func() bool { return true }}
	if code := MainEnv([]string{"push", "local", "-c", f.cfg}, strings.NewReader("n\n"), &out, &errb, env); code != 1 || !strings.Contains(out.String(), "Aplicar? [s/N]") {
		t.Fatalf("recusa: código %d\n%s\n%s", code, out.String(), errb.String())
	}
	if _, err := os.Stat(filepath.Join(f.dst, "a.txt")); err == nil {
		t.Fatal("enviou apesar da recusa")
	}
	out.Reset()
	if code := MainEnv([]string{"push", "local", "-c", f.cfg}, strings.NewReader("s\n"), &out, &errb, env); code != 0 {
		t.Fatalf("aceite: código %d\n%s", code, errb.String())
	}
	code, out2, _ := run(t, false, "plan", "naoexiste", "--json", "-c", f.cfg)
	if m := jsonOf(t, out2); code != 2 || m["error"] == nil || m["plan"] != nil {
		t.Fatalf("código %d: %s", code, out2)
	}
}
