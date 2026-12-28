package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/BrendownFerreira/deployer/internal/buildinfo"
	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/internal/plan"
	"github.com/BrendownFerreira/deployer/internal/state"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/trust"
	"github.com/BrendownFerreira/deployer/internal/update"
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
	trustCfg(t, f.cfg)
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
		if code, _, errs := run(t, false, args...); code != 2 || !strings.Contains(errs, "deployer help") && !strings.Contains(errs, "Uso:") {
			t.Fatalf("%v: código %d, stderr %q", args, code, errs)
		}
	}
}

// R-listing: o estado dentro do destino nunca entra na listagem, senão o --mirror o apagaria.
// Um temporário órfão (<nome>.<hex>.deployer-tmp) não vai para o plano: é aviso e o push o apaga.
func TestMirrorKeepsStateAndTmp(t *testing.T) {
	f := setup(t, nil)
	st := f.dst + "/.deployer-state"
	f = reconf(t, f, func(target map[string]any) { target["state_dir"] = st })
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	orphan := filepath.Join(f.dst, "sobra.txt.0a1b2c3d4e5f6789.deployer-tmp")
	write(t, orphan, "x")
	write(t, filepath.Join(f.dst, "estrangeiro.txt"), "x")
	code, out, errs := run(t, false, "push", "local", "--mirror", "--dry-run", "--json", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	m := jsonOf(t, out)
	del := planList(t, m, "delete")
	if !slices.Equal(del, []string{"estrangeiro.txt"}) {
		t.Fatalf("delete = %v", del)
	}
	if rd := planList(t, m, "remove_dir"); len(rd) != 0 {
		t.Fatalf("remove_dir = %v", rd)
	}
	if !slices.Contains(m["warnings"].([]any), any("temporários órfãos no destino: 1")) {
		t.Fatalf("warnings = %v", m["warnings"])
	}
	if _, err := os.Stat(orphan); err != nil {
		t.Fatal("--dry-run não pode apagar o temporário")
	}
	// o push de verdade preserva o estado e apaga o temporário
	if code, _, errs := run(t, false, "push", "local", "--mirror", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	if m, _ := filepath.Glob(filepath.Join(filepath.FromSlash(st), "*", "manifest-*.json")); len(m) == 0 {
		t.Fatal("manifesto sumiu")
	}
	if _, err := os.Stat(orphan); err == nil {
		t.Fatal("temporário órfão ficou")
	}
}

// I4: temporários órfãos (de um envio interrompido) somem em qualquer push com o lock, mesmo sem
// --mirror e mesmo com o plano vazio; um config.php.<hex>.deployer-tmp seria servido como texto.
func TestPushRemovesOrphanTempWithoutMirror(t *testing.T) {
	f := setup(t, nil)
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	orphan := filepath.Join(f.dst, "sub", "config.php.3141592653.deployer-tmp")
	write(t, orphan, "<?php $senha = 'x';")
	code, out, errs := run(t, false, "plan", "local", "--json", "-c", f.cfg)
	if m := jsonOf(t, out); code != 0 || !slices.Contains(m["warnings"].([]any), any("temporários órfãos no destino: 1")) {
		t.Fatalf("código %d, plan = %s, stderr %s", code, out, errs)
	}
	code, out, errs = run(t, false, "push", "local", "--yes", "--json", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	if _, err := os.Stat(orphan); err == nil {
		t.Fatalf("temporário órfão ficou: %s", out)
	}
	if fo := planList(t, jsonOf(t, out), "foreign"); !slices.Equal(fo, []string{"sub"}) {
		t.Fatalf("foreign = %v (o temporário não é estrangeiro)", fo)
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
	trustCfg(t, f.cfg)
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

// --- rodada de correções 1 ---

type homeT struct {
	transport.Transport
	home string
	err  error
}

func (h homeT) Home(context.Context) (string, error) { return h.home, h.err }

func TestStateGuardContainment(t *testing.T) {
	cases := []struct {
		name      string
		tg        config.Target
		loc       state.Location
		home      string
		homeErr   error
		wantRel   string
		undecided bool
	}{
		{"absolutos", config.Target{Type: "sftp", Path: "/srv/app"}, state.Location{Remote: true, Dir: "/srv/app/.st/id"}, "", errors.New("sem home"), ".st/id", false},
		{"ambos relativos", config.Target{Type: "sftp", Path: "app"}, state.Location{Remote: true, Dir: "app/.st/id"}, "", errors.New("sem home"), ".st/id", false},
		{"path relativo, estado absoluto, com home", config.Target{Type: "sftp", Path: "app"}, state.Location{Remote: true, Dir: "/home/u/app/.st/id"}, "/home/u", nil, ".st/id", false},
		{"estado relativo, path absoluto, com home", config.Target{Type: "sftp", Path: "/home/u/app"}, state.Location{Remote: true, Dir: "app/.st/id"}, "/home/u", nil, ".st/id", false},
		{"fora de path", config.Target{Type: "sftp", Path: "app"}, state.Location{Remote: true, Dir: "/home/u/.local/state/id"}, "/home/u", nil, "", false},
		{"sem home: não decide", config.Target{Type: "ftp", Path: "app"}, state.Location{Remote: true, Dir: "/srv/state/id"}, "", transport.ErrUnsupported, "", true},
		{"raiz . com estado relativo", config.Target{Type: "ftp", Path: "."}, state.Location{Remote: true, Dir: ".st/id"}, "", transport.ErrUnsupported, ".st/id", false},
		{"raiz ./ com estado relativo", config.Target{Type: "ftp", Path: "./"}, state.Location{Remote: true, Dir: ".st/id"}, "", transport.ErrUnsupported, ".st/id", false},
		{"raiz . com estado que sobe", config.Target{Type: "ftp", Path: "."}, state.Location{Remote: true, Dir: "../x"}, "", transport.ErrUnsupported, "", false},
		{"raiz a/./b", config.Target{Type: "sftp", Path: "a/./b"}, state.Location{Remote: true, Dir: "a/b/.st"}, "", transport.ErrUnsupported, ".st", false},
		{"raiz relativa, estado relativo fora", config.Target{Type: "sftp", Path: "app"}, state.Location{Remote: true, Dir: "outro/.st"}, "", transport.ErrUnsupported, "", false},
		{"raiz relativa, estado irmão com prefixo parecido", config.Target{Type: "sftp", Path: "app"}, state.Location{Remote: true, Dir: "app2/.st"}, "", transport.ErrUnsupported, "", false},
		{"raiz . e estado absoluto, com home", config.Target{Type: "ftp", Path: "."}, state.Location{Remote: true, Dir: "/home/u/.st"}, "/home/u", nil, ".st", false},
		{"estado só na origem", config.Target{Type: "ftp", Path: "app"}, state.Location{Dir: "C:/Users/x/state/id"}, "", transport.ErrUnsupported, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g, und := newStateGuard(context.Background(), homeT{home: c.home, err: c.homeErr}, &c.tg, c.loc)
			if strings.Join(g.rels, ",") != c.wantRel || und != c.undecided {
				t.Fatalf("rel=%q undecided=%v, quer %q %v", strings.Join(g.rels, ","), und, c.wantRel, c.undecided)
			}
		})
	}
}

// R22: path e state_dir escritos em formas diferentes (relativo/absoluto) não podem esconder o estado do --mirror.
func TestMirrorKeepsStateWithRelativePaths(t *testing.T) {
	for _, c := range []struct{ name, path, state string }{
		{"ambos relativos", "../dst", "../dst/.st"},
		{"path relativo", "../dst", ""},
		{"state relativo", "", "../dst/.st"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t, nil)
			f = reconf(t, f, func(tg map[string]any) {
				tg["path"], tg["state_dir"] = f.dst, f.dst+"/.st"
				if c.path != "" {
					tg["path"] = c.path
				}
				if c.state != "" {
					tg["state_dir"] = c.state
				}
			})
			if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
				t.Fatalf("código %d, stderr: %s", code, errs)
			}
			write(t, filepath.Join(f.dst, "estrangeiro.txt"), "x")
			code, out, errs := run(t, false, "push", "local", "--mirror", "--dry-run", "--json", "-c", f.cfg)
			if code != 0 {
				t.Fatalf("código %d, stderr: %s", code, errs)
			}
			m := jsonOf(t, out)
			if del := planList(t, m, "delete"); !slices.Equal(del, []string{"estrangeiro.txt"}) {
				t.Fatalf("delete = %v", del)
			}
			if code, _, errs := run(t, false, "push", "local", "--mirror", "--yes", "-c", f.cfg); code != 0 {
				t.Fatalf("código %d, stderr: %s", code, errs)
			}
			if mf, _ := filepath.Glob(filepath.Join(filepath.FromSlash(f.dst), ".st", "*", "manifest-*.json")); len(mf) < 2 {
				t.Fatalf("histórico de manifestos apagado: %v", mf)
			}
		})
	}
}

// Só a pasta do estado sai da listagem: o conteúdo irmão do projeto continua visível e o segundo plano é vazio.
func TestSecondPlanEmptyWithStateInsideTarget(t *testing.T) {
	for _, rel := range []string{"storage/deployer", ".local/state"} {
		t.Run(rel, func(t *testing.T) {
			f := setup(t, nil)
			write(t, filepath.Join(f.src, "storage", "x.txt"), "x")
			f = reconf(t, f, func(tg map[string]any) { tg["state_dir"] = f.dst + "/" + rel })
			if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
				t.Fatalf("código %d, stderr: %s", code, errs)
			}
			for _, args := range [][]string{{"plan", "local"}, {"push", "local", "--mirror", "--dry-run"}} {
				code, out, errs := run(t, false, append(args, "--json", "-c", f.cfg)...)
				if code != 0 {
					t.Fatalf("código %d, stderr: %s", code, errs)
				}
				m := jsonOf(t, out)
				for _, k := range []string{"mkdir", "upload", "chmod", "delete", "remove_dir", "drift", "foreign", "untracked_overwritten"} {
					if v := m["plan"].(map[string]any)[k].([]any); len(v) != 0 {
						t.Fatalf("%v: plan.%s = %v", args, k, v)
					}
				}
			}
		})
	}
}

func TestEscapeControlRunes(t *testing.T) {
	got := esc("a\x1b[2K\r\u0085\u202eb\u2028c")
	if want := `a\x1b[2K\x0d\x85\u202eb\u2028c`; got != want {
		t.Fatalf("esc = %q, quer %q", got, want)
	}
	if esc("ação-ok_é.txt") != "ação-ok_é.txt" {
		t.Fatal("esc alterou texto comum")
	}
	// o plano mostrado antes de "Aplicar?" não pode carregar o ESC do destino
	var out, errb bytes.Buffer
	a := &app{out: &out, err: &errb}
	a.printPlan("prod\x1b[2K", plan.Plan{Upload: []string{"ok.txt\x1b[2K\x1b[1A"}, Foreign: []string{"x\ny"}}, "files", nil, nil, config.Hooks{}, false)
	a.warn(newReport("plan", "x"), false, "aviso com \x1b[31m")
	a.finish(newReport("plan", "x"), global{}, errors.New("erro com \x1b[31m"))
	if s := out.String() + errb.String(); strings.ContainsFunc(strings.ReplaceAll(s, "\n", ""), unicode.IsControl) || !strings.Contains(s, `ok.txt\x1b[2K`) {
		t.Fatalf("saída com controle ou sem escape visível: %q", s)
	}
}

func TestLockHostWithEscapeIsEscaped(t *testing.T) {
	f := setup(t, nil)
	cfg, _ := config.Load(f.cfg)
	tg, _ := cfg.Target("local")
	li, _ := json.Marshal(state.LockInfo{Host: "h\x1b[2Kfake", PID: 1, Time: time.Now().UTC(), Token: "x"})
	write(t, filepath.Join(f.stateDir, state.TargetID(tg), "lock"), string(li))
	code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg)
	if code != 3 || strings.Contains(errs, "\x1b") || !strings.Contains(errs, `\x1b[2Kfake`) {
		t.Fatalf("código %d, stderr %q", code, errs)
	}
}

func TestPushJSONRequiresYes(t *testing.T) {
	f := setup(t, nil)
	var out, errb bytes.Buffer
	env := Env{IsTTY: func() bool { return true }}
	code := MainEnv([]string{"push", "local", "--json", "-c", f.cfg}, strings.NewReader("s\n"), &out, &errb, env)
	m := jsonOf(t, out.String())
	if code != 1 || !strings.Contains(m["error"].(string), "--yes") || strings.Contains(errb.String(), "Aplicar?") {
		t.Fatalf("código %d\n%s\n%s", code, out.String(), errb.String())
	}
	if _, err := os.Stat(filepath.Join(f.dst, "a.txt")); err == nil {
		t.Fatal("enviou sem confirmação")
	}
}

func TestScrubEverywhere(t *testing.T) {
	const secret = "S3CRET"
	// ponta a ponta: o caminho do destino é um arquivo, então o mkdir falha com o caminho (que contém o segredo) no erro
	f := setup(t, nil)
	bad := f.dst + "-" + secret
	write(t, bad, "arquivo")
	f = reconf(t, f, func(tg map[string]any) { tg["path"], tg["password_env"] = bad, "PW" })
	var out, errb bytes.Buffer
	env := Env{IsTTY: func() bool { return false }, Getenv: func(k string) string {
		if k == "PW" {
			return secret
		}
		return ""
	}}
	code := MainEnv([]string{"push", "local", "--yes", "--json", "-c", f.cfg}, strings.NewReader(""), &out, &errb, env)
	if code != 1 || strings.Contains(out.String()+errb.String(), secret) {
		t.Fatalf("código %d, vazou o segredo:\n%s\n%s", code, out.String(), errb.String())
	}
	failed := jsonOf(t, out.String())["result"].(map[string]any)["failed"].([]any)
	if len(failed) == 0 || !strings.Contains(failed[0].(map[string]any)["error"].(string), "***") {
		t.Fatalf("failed[].error sem a máscara: %s", out.String())
	}
	// unidade: aviso e erro final
	var o2, e2 bytes.Buffer
	a := &app{out: &o2, err: &e2, secrets: []string{secret}}
	rep := newReport("push", "x")
	a.warn(rep, false, "aviso com "+secret)
	a.finish(rep, global{json: true}, errors.New("erro com "+secret))
	if s := o2.String() + e2.String(); strings.Contains(s, secret) || !strings.Contains(rep.Warnings[0], "***") || !strings.Contains(rep.Error, "***") {
		t.Fatalf("vazou: %s", s)
	}
}

func TestPushEmptyPlanResultIsObject(t *testing.T) {
	f := setup(t, nil)
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	code, out, _ := run(t, false, "push", "local", "--yes", "--json", "-c", f.cfg)
	res, ok := jsonOf(t, out)["result"].(map[string]any)
	if code != 0 || !ok || res["uploaded"] == nil || res["failed"] == nil {
		t.Fatalf("código %d, result: %s", code, out)
	}
}

func TestPushJSONNullPlan(t *testing.T) {
	f := setup(t, nil)
	env := Env{IsTTY: func() bool { return false }, Getenv: os.Getenv, Now: time.Now,
		Connect: func(context.Context, *config.Target, bool) (transport.Transport, error) {
			return nil, errors.New("sem conexão")
		}}
	code, out, _ := runEnv(env, "push", "local", "--yes", "--json", "-c", f.cfg)
	if code != 1 || !strings.Contains(out, `"plan": null`) || !strings.Contains(out, `"result": null`) {
		t.Fatalf("código %d, stdout: %s", code, out)
	}
}

func TestParseCmdAtLeast(t *testing.T) {
	var errb bytes.Buffer
	a := &app{out: io.Discard, err: &errb}
	if _, code, ok := a.parseCmd(a.newFlagSet("pull"), []string{"a"}, -2); ok || code != 2 ||
		!strings.Contains(errb.String(), "pull espera ao menos 2 argumento(s), recebeu 1") {
		t.Fatalf("código %d, stderr: %s", code, errb.String())
	}
	if pos, _, ok := a.parseCmd(a.newFlagSet("pull"), []string{"a", "b", "c"}, -2); !ok || len(pos) != 3 {
		t.Fatalf("posicionais: %v", pos)
	}
	if code, _, errs := run(t, false, "pull"); code != 2 || !strings.Contains(errs, "pull espera ao menos 1 argumento(s), recebeu 0; uso: deployer pull <alvo> [origem[/caminho]...]") {
		t.Fatalf("pull sem alvo: código %d, stderr: %s", code, errs)
	}
}

func TestUsageErrorsStillPrintJSON(t *testing.T) {
	for _, args := range [][]string{{"plan", "--json"}, {"plan", "x", "--nope", "--json"}, {"naoexiste", "--json"}} {
		code, out, _ := run(t, false, args...)
		if m := jsonOf(t, out); code != 2 || m["error"] == nil {
			t.Fatalf("%v: código %d, stdout %s", args, code, out)
		}
	}
}

// updEnv monta um Env com um Checker apontando para um servidor de teste que anuncia latest.
func updEnv(t *testing.T, latest string) Env {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"tag_name":%q,"html_url":"https://github.com/BrendownFerreira/deployer/releases/tag/%s"}`, latest, latest)
	}))
	t.Cleanup(srv.Close)
	prev := buildinfo.Version
	buildinfo.Version = "1.2.0"
	t.Cleanup(func() { buildinfo.Version = prev })
	return Env{IsTTY: func() bool { return false }, Getenv: os.Getenv, Now: time.Now, Update: &update.Checker{
		Endpoint: srv.URL, CacheFile: filepath.Join(t.TempDir(), "update.json"), Client: srv.Client(),
		Getenv: func(string) string { return "" },
	}}
}

func runEnv(env Env, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := MainEnv(args, strings.NewReader(""), &out, &errb, env)
	return code, out.String(), errb.String()
}

func TestJSONHasUpdate(t *testing.T) {
	f := setup(t, nil)
	code, out, _ := runEnv(updEnv(t, "v1.4.0"), "plan", "local", "-c", f.cfg, "--json")
	if code != 0 {
		t.Fatalf("code %d", code)
	}
	u, _ := jsonOf(t, out)["update"].(map[string]any)
	if u["current"] != "1.2.0" || u["latest"] != "1.4.0" || u["url"] != "https://github.com/BrendownFerreira/deployer/releases/tag/v1.4.0" {
		t.Fatalf("update: %v", u)
	}
}

func TestTextUpdateNoticeOnStderr(t *testing.T) {
	f := setup(t, nil)
	code, out, errb := runEnv(updEnv(t, "v1.4.0"), "plan", "local", "-c", f.cfg)
	want := "deployer v1.4.0 disponível (você usa v1.2.0): https://github.com/BrendownFerreira/deployer/releases/tag/v1.4.0\n"
	if code != 0 || !strings.HasSuffix(errb, want) || strings.Contains(out, "disponível") {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, out, errb)
	}
}

func TestUpdateIsNullWhenUpToDate(t *testing.T) {
	f := setup(t, nil)
	_, out, errb := runEnv(updEnv(t, "v1.2.0"), "plan", "local", "-c", f.cfg, "--json")
	if jsonOf(t, out)["update"] != nil || errb != "" {
		t.Fatalf("out %s err %s", out, errb)
	}
}

func TestVersionCheck(t *testing.T) {
	code, out, _ := runEnv(updEnv(t, "v1.4.0"), "version", "--check")
	if code != 0 || !strings.Contains(out, "deployer v1.2.0") || !strings.Contains(out, "v1.4.0 disponível") {
		t.Fatalf("code %d out %s", code, out)
	}
	code, out, _ = runEnv(updEnv(t, "v1.2.0"), "version", "--check")
	if code != 0 || !strings.Contains(out, "atualizado") {
		t.Fatalf("code %d out %s", code, out)
	}
	code, out, _ = runEnv(updEnv(t, "v1.4.0"), "version", "--check", "--json")
	m := jsonOf(t, out)
	if code != 0 || m["update"].(map[string]any)["latest"] != "1.4.0" || m["version"] != "1.2.0" {
		t.Fatalf("code %d out %s", code, out)
	}
}

// Sem versão para comparar, o --check ainda diz qual é a última release.
func TestVersionCheckOnDevBuild(t *testing.T) {
	env := updEnv(t, "v1.4.0")
	buildinfo.Version = "dev"
	code, out, errb := runEnv(env, "version", "--check")
	want := "deployer dev (versão de desenvolvimento)\núltima release: v1.4.0: https://github.com/BrendownFerreira/deployer/releases/tag/v1.4.0\n"
	if code != 0 || out != want || errb != "" {
		t.Fatalf("code %d out %q err %q", code, out, errb)
	}
}

func TestVersionCheckFailureKeepsExit0(t *testing.T) {
	env := updEnv(t, "v1.4.0")
	env.Update.Endpoint = "http://127.0.0.1:1/"
	code, out, errb := runEnv(env, "version", "--check")
	if code != 0 || !strings.Contains(out, "deployer v1.2.0") || !strings.Contains(errb, "consulta") {
		t.Fatalf("code %d out %s err %s", code, out, errb)
	}
}

// hangEnv é um updEnv cujo servidor nunca responde.
func hangEnv(t *testing.T) Env {
	t.Helper()
	env := updEnv(t, "v1.4.0")
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-done:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(done) }) // roda antes de srv.Close: libera o handler
	env.Update.Endpoint, env.Update.Client = srv.URL, srv.Client()
	return env
}

func TestFailedCommandDoesNotWaitForUpdate(t *testing.T) {
	t0 := time.Now()
	code, out, errb := runEnv(hangEnv(t), "plan", "local", "-c", filepath.Join(t.TempDir(), "nao-existe.json"))
	if d := time.Since(t0); d > time.Second {
		t.Fatalf("esperou %v pela consulta", d)
	}
	if code != 2 || strings.Contains(out+errb, "disponível") {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, out, errb)
	}
}

func TestHangingUpdateIsBoundedAndHarmless(t *testing.T) {
	f := setup(t, nil)
	t0 := time.Now()
	code, out, _ := runEnv(hangEnv(t), "plan", "local", "-c", f.cfg, "--json")
	if d := time.Since(t0); d > 3*time.Second {
		t.Fatalf("demorou %v", d)
	}
	m := jsonOf(t, out)
	if v, present := m["update"]; code != 0 || !present || v != nil {
		t.Fatalf("code %d update %v (presente=%v)", code, v, present)
	}
}

// I2: renomear mudando só maiúsculas não pode apagar o arquivo recém-enviado num destino que
// ignora maiúsculas (NTFS). Vale também para pastas.
func TestCaseOnlyRenameKeepsFile(t *testing.T) {
	f := setup(t, nil)
	write(t, filepath.Join(f.src, "Foo.txt"), "v1")
	write(t, filepath.Join(f.src, "Assets", "x.css"), "css")
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	for _, mv := range [][2]string{{"Foo.txt", "foo.txt"}, {"Assets", "assets"}} {
		if err := os.Rename(filepath.Join(f.src, mv[0]), filepath.Join(f.src, mv[1])); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(f.src, "foo.txt"), "v2")
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	for p, want := range map[string]string{"foo.txt": "v2", "assets/x.css": "css"} {
		if b, err := os.ReadFile(filepath.Join(f.dst, p)); err != nil || string(b) != want {
			t.Fatalf("%s no destino: %q, %v", p, b, err)
		}
	}
	code, out, errs := run(t, false, "push", "local", "--mirror", "--dry-run", "--json", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	m := jsonOf(t, out)
	if del, rd := planList(t, m, "delete"), planList(t, m, "remove_dir"); len(del)+len(rd) != 0 {
		t.Fatalf("plano seguinte apaga: delete=%v remove_dir=%v", del, rd)
	}
}

// D1: validate confere também o que só o plan descobria: glob de exclude inválido, defaults
// relativos e regra de permissão negada, em qualquer alvo.
func TestValidateChecksExcludeAndPermissions(t *testing.T) {
	cases := map[string]func(cfg, target map[string]any){
		"exclude do alvo": func(_, tg map[string]any) { tg["exclude"] = []string{"[abc"} },
		"defaults relativo": func(cfg, _ map[string]any) {
			cfg["permissions"] = map[string]any{"defaults": map[string]any{"file": "u+x"}}
		},
		"regra negada": func(_, tg map[string]any) {
			tg["permissions"] = map[string]any{"rules": map[string]any{"!x/**": "0600"}}
		},
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			f := setup(t, mut)
			code, out, errs := run(t, false, "validate", "--json", "-c", f.cfg)
			if m := jsonOf(t, out); code != 2 || m["error"] == nil {
				t.Fatalf("código %d, stdout %s, stderr %s", code, out, errs)
			}
		})
	}
}

// C1: o arquivo de config passado com -c, quando mora dentro da origem, não sobe (como o deployer.json).
func TestConfigFileInsideSourceIsNotUploaded(t *testing.T) {
	f := setup(t, nil)
	b, _ := os.ReadFile(f.cfg)
	var cfg map[string]any
	_ = json.Unmarshal(b, &cfg)
	cfg["source"] = ".." // o config fica em src/conf; a origem continua sendo src
	b, _ = json.Marshal(cfg)
	other := filepath.Join(f.src, "conf", "prod [1].json")
	write(t, other, string(b))
	trustCfg(t, other)
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", other); code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(f.dst, "conf", "prod [1].json")); err == nil {
		t.Fatal("o arquivo de config subiu")
	}
	if _, err := os.Stat(filepath.Join(f.dst, "a.txt")); err != nil {
		t.Fatalf("a.txt não subiu: %v", err)
	}
}

// C2: stdin vindo de NUL (Windows) ou /dev/null é dispositivo de caractere, mas não é terminal.
func TestStdinFromNullDeviceIsNotTTY(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	old := os.Stdin
	os.Stdin = null
	defer func() { os.Stdin = old }()
	if stdinIsTTY() {
		t.Fatalf("stdin de %s foi tratado como terminal", os.DevNull)
	}
}

func TestValidateTargetVars(t *testing.T) {
	f := setup(t, func(cfg, target map[string]any) {
		target["path"] = "${DEP_VALIDATE_MISSING}"
	})
	if code, _, errs := run(t, false, "validate", "-c", f.cfg); code != 0 {
		t.Fatalf("sem --target, variável ausente não é erro: %d %s", code, errs)
	}
	code, _, errs := run(t, false, "validate", "--target", "local", "-c", f.cfg)
	if code != 2 || !strings.Contains(errs, "DEP_VALIDATE_MISSING") {
		t.Fatalf("com --target: %d %s", code, errs)
	}
	if code, _, _ := run(t, false, "validate", "--target", "nope", "-c", f.cfg); code != 2 {
		t.Fatalf("alvo inexistente: %d", code)
	}
}

// A sobreposição não depende da variável que falta: o validate a acusa sem --target.
func TestValidateOverlapWithVarMissing(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "deployer.json")
	for path, want := range map[string]int{"app/dados": 2, "fora": 0} {
		write(t, cfg, `{"source":"app","targets":{"l":{"type":"local","path":"`+path+`","exclude":["${DEP_VALIDATE_MISSING}"]}}}`)
		code, _, errs := run(t, false, "validate", "-c", cfg)
		if code != want || strings.Contains(errs, "se sobrepõem") != (want == 2) {
			t.Errorf("%s: %d %s", path, code, errs)
		}
	}
}

// trustCfg confia no config gravado por um teste (quase todo config do setup é sensível: path local fora da pasta).
func trustCfg(t *testing.T, path string) {
	t.Helper()
	cfg, err := config.Load(path)
	if err != nil {
		return
	}
	b, _ := os.ReadFile(path)
	s, err := trust.Assess(cfg, b)
	if err != nil || !s.Sensitive {
		return
	}
	dir, err := paths.StateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := trust.Record(dir, path, trust.ConfigHash(cfg, b)); err != nil {
		t.Fatal(err)
	}
}

func TestValidatePull(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "deployer.json")
	validate := func(pull string) (int, string) {
		write(t, cfg, `{"targets":{"p":{"type":"sftp","host":"h","user":"u","path":"/srv","pull":`+pull+`}}}`)
		code, _, errs := run(t, false, "validate", "-c", cfg)
		return code, errs
	}
	if code, errs := validate(`{"logs":{"path":"storage/logs","exclude":["["]}}`); code != 2 || !strings.Contains(errs, `origem "logs"`) {
		t.Fatalf("%d %s", code, errs)
	}
	// alvo com variável ausente no próprio exclude: a origem continua sendo conferida
	write(t, cfg, `{"targets":{"p":{"type":"sftp","host":"h","user":"u","path":"/srv","exclude":["${FALTA_NO_ALVO}"],"pull":{"logs":{"path":"l","exclude":["["]}}}}}`)
	if code, _, errs := run(t, false, "validate", "-c", cfg); code != 2 || !strings.Contains(errs, `origem "logs"`) {
		t.Fatalf("%d %s", code, errs)
	}
	// o bloco da §4 de docs/design/pull.md
	if code, errs := validate(`{
	  "database": { "path": "storage/app/private/backups/database", "latest": 1 },
	  "files":    { "path": "storage/app/private/backups/system", "latest": 1 },
	  "logs":     { "path": "storage/logs", "to": "storage/logs/prod", "exclude": [".gitignore"] },
	  "dump": { "path": "storage/app/dump", "hooks": { "remote": {
	    "before": ["umask 077; rm -rf storage/app/dump && mkdir -p storage/app/dump && ./scripts/dump.sh > storage/app/dump/parcial && mv storage/app/dump/parcial storage/app/dump/banco-$(date +%F-%H%M).sql.gz"],
	    "after": ["rm -rf storage/app/dump"] } } }
	}`); code != 0 {
		t.Fatalf("%d %s", code, errs)
	}
}

func TestExplainTemp(t *testing.T) {
	f := setup(t, nil)
	code, out, errs := run(t, false, "explain", "x.0a.deployer-tmp", "-c", f.cfg)
	if code != 0 || !strings.Contains(out, "excluído (temporário do deployer)") {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
	// só o arquivo é temporário: a pasta com esse nome vai no push
	code, out, errs = run(t, false, "explain", "x.0a.deployer-tmp/", "-c", f.cfg)
	if code != 0 || !strings.Contains(out, "  incluído") {
		t.Fatalf("pasta: código %d\n%s\n%s", code, out, errs)
	}
}

// Byte solto (0x9b é o CSI de 8 bits) não sai cru; o U+FFFD de verdade fica.
func TestEscapeInvalidUTF8(t *testing.T) {
	for in, want := range map[string]string{"a\x9b31mX": `a\x9b31mX`, "\xff\u202e\ufffd\xc3": `\xff\u202e` + "\ufffd" + `\xc3`} {
		if got := esc(in); got != want {
			t.Errorf("esc(%q) = %q, quer %q", in, got, want)
		}
	}
}

// A linha é colada no deployer.json: nada que o esc do terminal troque por \xNN, que o JSON não aceita.
func TestJSONLineStaysJSON(t *testing.T) {
	const in = "/a\x7f\u0080\u009f\u00ad\U000e0001&\"\n/"
	line := jsonLine(in)
	var back string
	if err := json.Unmarshal([]byte(esc(line)), &back); err != nil || back != in {
		t.Fatalf("%q -> %q, %v", line, back, err)
	}
	for _, want := range []string{`\u007f`, `\u0080`, `\u009f`, `\u00ad`, `&`} {
		if !strings.Contains(line, want) {
			t.Errorf("falta %s em %s", want, line)
		}
	}
}

func TestValidateRefusesPullDestination(t *testing.T) {
	tos := []string{".git/x", "HEAD", "GIT~1/a", "deployer.json"}
	if runtime.GOOS == "windows" { // ali é o mesmo arquivo
		tos = append(tos, "DEPLOYER.JSON")
	}
	for _, to := range tos {
		f := setup(t, func(_, tg map[string]any) { tg["pull"] = obj{"d": obj{"path": "d", "to": to}} })
		code, _, errs := run(t, false, "validate", "-c", f.cfg)
		pcode, _, perrs := run(t, false, "pull", "local", "--dry-run", "-c", f.cfg)
		if code != 2 || pcode != 2 || errs != perrs {
			t.Errorf("%s: validate %d %q, pull %d %q", to, code, errs, pcode, perrs)
		}
	}
}

func TestSkillUnknownSubcommandJSON(t *testing.T) {
	code, out, _ := run(t, false, "skill", "foo", "--json")
	if m := jsonOf(t, out); code != 2 || m["command"] != "skill" || m["error"] == nil {
		t.Fatalf("código %d, %s", code, out)
	}
}

// O erro do schema sai com um item por linha, sempre na mesma ordem; o conteúdo do arquivo não abre linha.
func TestSchemaErrorIsReadable(t *testing.T) {
	p := filepath.Join(t.TempDir(), "deployer.json")
	write(t, p, `{"zz":1,"aa":1,"targets":{
		"b":{"type":"xx","path":"/x"},
		"a":{"type":"sftp","host":"h","sourc":".","dest":"/x"},
		"c\nerro: falso":{"type":"local"},
		"d":{"type":"local","path":"/x","permissions":{"rules":{"*":9}}}}}`)
	want := "erro: config: " + p + `: fora do formato do deployer.json:
  - additional properties 'aa', 'zz' not allowed
  - at '/targets/a': additional properties 'dest', 'sourc' not allowed
  - at '/targets/a': missing property 'path'
  - at '/targets/a': missing property 'user'
  - at '/targets/b/type': value must be one of 'sftp', 'ftp', 'local'
  - at '/targets/c\nerro: falso': missing property 'path'
  - at '/targets/d/permissions/rules/*': 'oneOf' failed, none matched
    - at '/targets/d/permissions/rules/*': got number, want object
    - at '/targets/d/permissions/rules/*': got number, want string
confira a grafia; se a chave é de uma versão mais nova, atualize o deployer: https://github.com/BrendownFerreira/deployer/releases/latest
`
	for range 20 { // a ordem do validador vem de um map
		code, out, errs := run(t, false, "validate", "--json", "-c", p)
		if code != 2 || errs != want {
			t.Fatalf("código %d\n%s\nqueria\n%s", code, errs, want)
		}
		if m := jsonOf(t, out); "erro: "+m["error"].(string)+"\n" != want {
			t.Fatalf("json: %q", m["error"])
		}
	}
}

func TestJoinErrStaysOnOneLine(t *testing.T) {
	a, b := errors.New("a"), errors.New("b")
	if err := joinErr(a, b); err.Error() != "a; b" || !errors.Is(err, a) || !errors.Is(err, b) {
		t.Errorf("%v", err)
	}
	if joinErr(a, nil) != a || joinErr(nil, b) != b || joinErr(nil, nil) != nil {
		t.Error("com um só erro, ele volta como está")
	}
}

// O destino de files é enviado (com 600 e as regras), embora entre no exclude para nunca ser apagado.
func TestExplainFilesDestination(t *testing.T) {
	f := setup(t, func(_, tg map[string]any) {
		tg["files"] = obj{"cfg/.env": "a.txt", "b.env": "a.txt"}
		tg["permissions"] = obj{"defaults": obj{"file": "0644"}, "rules": obj{"cfg/.env": "g+r"}}
	})
	for arg, want := range map[string]string{"cfg/.env": "0640", "b.env": "0600"} {
		code, out, errs := run(t, false, "explain", arg, "--target", "local", "-c", f.cfg)
		if code != 0 || !strings.Contains(out, "enviado por files") || strings.Contains(out, "excluído") || !strings.Contains(out, "modo final: "+want) {
			t.Errorf("%s: %d %q %q", arg, code, out, errs)
		}
	}
	if _, out, _ := run(t, false, "explain", "b.env/", "--target", "local", "-c", f.cfg); strings.Contains(out, "files") {
		t.Errorf("pasta não é destino de files: %q", out)
	}
}
