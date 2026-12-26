package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/trust"
)

// untrust apaga o trust.json: o config que o setup confiou volta a ser desconhecido.
func untrust(t *testing.T) {
	t.Helper()
	dir, err := paths.StateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "trust.json")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

// rawRewrite regrava o config sem confiar nele.
func rawRewrite(t *testing.T, f fx, mutate func(cfg map[string]any)) {
	t.Helper()
	b, _ := os.ReadFile(f.cfg)
	var cfg map[string]any
	_ = json.Unmarshal(b, &cfg)
	mutate(cfg)
	b, _ = json.Marshal(cfg)
	write(t, f.cfg, string(b))
}

func runIn(t *testing.T, tty bool, stdin string, env Env, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	env.IsTTY, env.Getenv, env.Now = func() bool { return tty }, os.Getenv, time.Now
	code := MainEnv(args, strings.NewReader(stdin), &out, &errb, env)
	return code, out.String(), errb.String()
}

func untrustedFx(t *testing.T) (fx, *int, Env) {
	t.Helper()
	f, fk, env := hooksFx(t, map[string]any{"local": map[string]any{"before": []string{"echo x>marker.txt"}}})
	n := 0
	env.Connect = func(context.Context, *config.Target, bool) (transport.Transport, error) { n++; return fk, nil }
	untrust(t)
	return f, &n, env
}

func TestUntrustedStopsBeforeAnything(t *testing.T) {
	f, n, env := untrustedFx(t)
	code, _, errs := runIn(t, false, "", env, "push", "local", "--yes", "-c", f.cfg)
	if code != 2 || !strings.Contains(errs, "não confiável") || !strings.Contains(errs, "deployer trust -c") {
		t.Fatalf("push: código %d, stderr: %s", code, errs)
	}
	code, out, _ := runIn(t, false, "", env, "plan", "local", "--json", "-c", f.cfg)
	if e, _ := jsonOf(t, out)["error"].(string); code != 2 || !strings.Contains(e, "deployer trust") {
		t.Fatalf("plan --json: código %d: %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(f.src, "marker.txt")); err == nil {
		t.Fatal("o hook rodou")
	}
	if *n != 0 {
		t.Fatalf("Connect chamado %d vezes", *n)
	}
}

func TestTrustPromptThenApply(t *testing.T) {
	f, _, env := untrustedFx(t)
	code, out, errs := runIn(t, true, "s\ns\n", env, "push", "local", "-c", f.cfg)
	if code != 0 || !strings.Contains(out, "Confiar neste deployer.json?") || !strings.Contains(out, "Aplicar?") {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
	code, out, errs = runIn(t, true, "", env, "push", "local", "--yes", "-c", f.cfg)
	if code != 0 || strings.Contains(out, "Confiar") {
		t.Fatalf("2º push: código %d\n%s\n%s", code, out, errs)
	}
}

func TestTrustPromptNo(t *testing.T) {
	f, _, env := untrustedFx(t)
	if code, out, errs := runIn(t, true, "n\n", env, "plan", "local", "-c", f.cfg); code != 2 {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
	dir, _ := paths.StateDir()
	b, _ := os.ReadFile(f.cfg)
	if trust.Trusted(dir, f.cfg, trust.Hash(b)) {
		t.Fatal("confiou apesar do não")
	}
}

func TestTrustChangeAsksAgain(t *testing.T) {
	f, _, env := untrustedFx(t)
	if code, _, errs := runIn(t, true, "s\n", env, "plan", "local", "-c", f.cfg); code != 0 {
		t.Fatalf("confiar: %d %s", code, errs)
	}
	rawRewrite(t, f, func(cfg map[string]any) { cfg["exclude"] = []string{"nada"} })
	if code, _, errs := runIn(t, false, "", env, "plan", "local", "-c", f.cfg); code != 2 || !strings.Contains(errs, "não confiável") {
		t.Fatalf("código %d: %s", code, errs)
	}
}

func TestTrustCRLFStillTrusted(t *testing.T) {
	f, _, env := untrustedFx(t)
	b, _ := os.ReadFile(f.cfg)
	var v any
	_ = json.Unmarshal(b, &v)
	b, _ = json.MarshalIndent(v, "", "  ") // com quebras de linha, para o CRLF fazer diferença
	write(t, f.cfg, string(b)+"\n")
	if code, _, errs := runIn(t, true, "s\n", env, "plan", "local", "-c", f.cfg); code != 0 {
		t.Fatalf("confiar: %d %s", code, errs)
	}
	write(t, f.cfg, strings.ReplaceAll(string(b)+"\n", "\n", "\r\n"))
	if code, _, errs := runIn(t, false, "", env, "plan", "local", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d: %s", code, errs)
	}
}

// Todo alvo local é sensível, mesmo com path dentro da pasta do config e sem hooks/files/${VAR}.
func TestLocalInsideStillNeedsTrust(t *testing.T) {
	f := setup(t, nil)
	write(t, filepath.Join(f.src, "sub", "a.txt"), "hello")
	rawRewrite(t, f, func(cfg map[string]any) {
		cfg["source"] = "sub"
		tg := cfg["targets"].(map[string]any)["local"].(map[string]any)
		tg["path"] = filepath.ToSlash(filepath.Join(f.src, "out"))
	})
	untrust(t)
	if code, _, errs := run(t, false, "plan", "local", "-c", f.cfg); code != 2 || !strings.Contains(errs, "não confiável") {
		t.Fatalf("código %d: %s", code, errs)
	}
}

func TestTrustSummaryShowsEverythingRaw(t *testing.T) {
	t.Setenv("ZPROBE_HOST", "valorsecretohost")
	t.Setenv("ZPROBE_PW", "valorsecretopw")
	t.Setenv("ZPROBE_SRC", "valorsecretosrc")
	f, _, env := hooksFx(t, map[string]any{"local": map[string]any{"before": []string{"echo antes"}}, "remote": map[string]any{"after": []string{"restart-svc"}}})
	other := filepath.ToSlash(t.TempDir())
	rawRewrite(t, f, func(cfg map[string]any) {
		cfg["source"] = "../${ZPROBE_SRC}"
		tg := cfg["targets"].(map[string]any)["local"].(map[string]any)
		tg["host"], tg["password_env"] = "${ZPROBE_HOST}", "${ZPROBE_PW}"
		tg["files"] = map[string]any{".env": "../segredos/prod.env"}
		cfg["targets"].(map[string]any)["loc"] = map[string]any{"type": "local", "path": other + "/o"}
	})
	untrust(t)
	code, out, errs := runIn(t, true, "n\n", env, "plan", "local", "-c", f.cfg)
	if code != 2 {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
	for _, want := range []string{"hooks.local.before: echo antes", "hooks.remote.after: restart-svc", ".env", "../segredos/prod.env",
		`servidor: sftp host "${ZPROBE_HOST}", usuário "u", path "` + f.dst + `"`, "${ZPROBE_HOST} em host", "${ZPROBE_PW} em password_env", "${ZPROBE_SRC} em source", "alvo loc:", "path local: " + other + "/o", "source fora da pasta do config:"} {
		if !strings.Contains(out, want) {
			t.Errorf("sem %q em:\n%s", want, out)
		}
	}
	if strings.Count(out, "em password_env") != 1 {
		t.Errorf("password_env repetido:\n%s", out)
	}
	if i, j := strings.Index(out, "source fora"), strings.Index(out, "alvo "); i < j {
		t.Errorf("as linhas de source vêm por último:\n%s", out)
	}
	for _, sec := range []string{"valorsecretohost", "valorsecretopw", "valorsecretosrc"} {
		if strings.Contains(out+errs, sec) {
			t.Errorf("valor %q vazou", sec)
		}
	}
}

func TestTrustTTYJSONFailsWithoutPrompt(t *testing.T) {
	f, n, env := untrustedFx(t)
	code, out, _ := runIn(t, true, "s\n", env, "plan", "local", "--json", "-c", f.cfg)
	if e, _ := jsonOf(t, out)["error"].(string); code != 2 || !strings.Contains(e, "deployer trust") || strings.Contains(out, "Confiar") || *n != 0 {
		t.Fatalf("código %d, Connect %d: %s", code, *n, out)
	}
}

func TestTrustRecordFailureStops(t *testing.T) {
	f, n, env := untrustedFx(t)
	dir, _ := paths.StateDir()
	if err := os.MkdirAll(filepath.Join(dir, "trust.json"), 0o755); err != nil { // Record não consegue ler nem gravar
		t.Fatal(err)
	}
	code, _, errs := runIn(t, true, "s\n", env, "push", "local", "--yes", "-c", f.cfg)
	if code != 2 || *n != 0 {
		t.Fatalf("código %d, Connect %d: %s", code, *n, errs)
	}
	if _, err := os.Stat(filepath.Join(f.src, "marker.txt")); err == nil {
		t.Fatal("o hook rodou")
	}
}

func TestTrustMessageQuotesPath(t *testing.T) {
	f, _, env := untrustedFx(t)
	_, _, errs := runIn(t, false, "", env, "plan", "local", "-c", f.cfg)
	if !strings.Contains(errs, `deployer trust -c "`+f.cfg+`"`) {
		t.Fatalf("stderr: %s", errs)
	}
}

func TestTrustCmdRecords(t *testing.T) {
	f, _, env := untrustedFx(t)
	code, out, errs := runIn(t, false, "", env, "trust", "-c", f.cfg)
	if code != 0 || !strings.Contains(out, "confiado:") || !strings.Contains(out, "echo x>marker.txt") {
		t.Fatalf("trust: código %d\n%s\n%s", code, out, errs)
	}
	if code, _, errs := runIn(t, false, "", env, "plan", "local", "-c", f.cfg); code != 0 {
		t.Errorf("plan depois de trust: código %d: %s", code, errs)
	}
}

func TestTrustCmdJSON(t *testing.T) {
	f, _, env := untrustedFx(t)
	code, out, errs := runIn(t, false, "", env, "trust", "-c", f.cfg, "--json")
	if code != 0 {
		t.Fatalf("código %d: %s", code, errs)
	}
	m := jsonOf(t, out)
	data, _ := os.ReadFile(f.cfg)
	if m["format"] != float64(1) || m["command"] != "trust" || m["sensitive"] != true || m["sha256"] != trust.Hash(data) {
		t.Errorf("JSON inesperado: %v", m)
	}
}

func TestTrustCmdNotSensitive(t *testing.T) {
	f := setup(t, func(_ map[string]any, tg map[string]any) { // alvo local é sempre sensível; este é sftp
		tg["type"], tg["host"], tg["user"] = "sftp", "h.example", "u"
		tg["path"] = "/var/www"
	})
	untrust(t)
	code, out, errs := run(t, false, "trust", "-c", f.cfg)
	if code != 0 || !strings.Contains(out, "nada a confiar: o config não tem hooks, files, pull, ${VAR}, env_file nem source fora da pasta") {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
	dir, _ := paths.StateDir()
	if _, err := os.Stat(filepath.Join(dir, "trust.json")); err == nil {
		t.Error("trust.json não deveria existir")
	}
}

func TestTrustPrintsPull(t *testing.T) {
	t.Setenv("X", "segredo")
	f := setup(t, func(_ map[string]any, tg map[string]any) {
		tg["type"], tg["host"], tg["user"], tg["path"] = "sftp", "h.example", "u", "/srv/app"
		tg["pull"] = map[string]any{"logs": map[string]any{"path": "storage/logs", "to": "in/logs",
			"hooks": map[string]any{"local": map[string]any{"after": []string{"eco ${X}"}}}}}
	})
	untrust(t)
	code, out, errs := run(t, false, "trust", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
	for _, want := range []string{
		"  pull logs: /srv/app/storage/logs → " + filepath.Join(filepath.Dir(f.cfg), "in", "logs") + "\n",
		"  pull logs hooks.local.after: eco ${X}\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("sem %q em:\n%s", want, out)
		}
	}
	if strings.Contains(out+errs, "segredo") {
		t.Errorf("valor vazou:\n%s%s", out, errs)
	}
}

// O que vem do config não pode reescrever o terminal nem forjar linhas no resumo.
func TestTrustPrintsPullEscaped(t *testing.T) {
	f := setup(t, func(_ map[string]any, tg map[string]any) {
		tg["type"], tg["host"], tg["user"], tg["path"] = "sftp", "h.example", "u", "/srv/\x1b[2K"
		tg["pull"] = map[string]any{"lo\u202egs": map[string]any{"path": "a", "to": "x\ny",
			"hooks": map[string]any{"remote": map[string]any{"before": []string{"dump \x1b[2J"}}}}}
	})
	untrust(t)
	code, out, errs := run(t, false, "trust", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
	for _, want := range []string{
		`  pull lo\u202egs: /srv/\x1b[2K/a → ` + filepath.Join(filepath.Dir(f.cfg), `x\x0ay`) + "\n",
		`  pull lo\u202egs hooks.remote.before: dump \x1b[2J` + "\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("sem %q em:\n%s", want, out)
		}
	}
}
