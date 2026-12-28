package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/hooks"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/local"
)

// fakeRunner é um transporte local que também executa comandos: grava cada um e devolve o código configurado.
type fakeRunner struct {
	transport.Transport
	dst      string
	cmds     []string
	codes    map[string]int    // por trecho do comando
	on       map[string]func() // idem: roda antes de devolver o código
	out      map[string]string // idem: o que sai em stdout
	echo     bool
	exists   map[string]bool // a.txt existia no destino quando o comando rodou
	dstDir   map[string]bool // a pasta do destino existia quando o comando rodou
	failPath string          // Write de um caminho com este sufixo falha
	warns    []string
	failLink bool
}

func (f *fakeRunner) Link(ctx context.Context, to, p string) error {
	if f.failLink {
		return os.ErrPermission
	}
	return f.Transport.(transport.Linker).Link(ctx, to, p)
}

func (f *fakeRunner) Readlink(ctx context.Context, p string) (string, error) {
	return f.Transport.(transport.Linker).Readlink(ctx, p)
}

func (f *fakeRunner) Rename(ctx context.Context, from, to string) error {
	return f.Transport.(transport.Linker).Rename(ctx, from, to)
}

func (f *fakeRunner) Warnings() []string { return f.warns }

func (f *fakeRunner) Write(ctx context.Context, p string, r io.Reader, mode uint32) error {
	if f.failPath != "" && strings.Contains(p, f.failPath) {
		return os.ErrPermission
	}
	return f.Transport.Write(ctx, p, r, mode)
}

func (f *fakeRunner) Run(_ context.Context, cmd string, stdout, _ io.Writer) (int, error) {
	f.cmds = append(f.cmds, cmd)
	_, err := os.Stat(filepath.Join(filepath.FromSlash(f.dst), "a.txt"))
	f.exists[cmd] = err == nil
	fi, err := os.Stat(filepath.FromSlash(f.dst))
	f.dstDir[cmd] = err == nil && fi.IsDir()
	if f.echo {
		io.WriteString(stdout, "recebi: "+cmd+"\n")
	}
	for k, text := range f.out {
		if strings.Contains(cmd, k) {
			io.WriteString(stdout, text)
		}
	}
	for k, do := range f.on {
		if strings.Contains(cmd, k) {
			do()
		}
	}
	for k, c := range f.codes {
		if strings.Contains(cmd, k) {
			return c, nil
		}
	}
	return 0, nil
}

func newFake(f fx) *fakeRunner {
	return &fakeRunner{Transport: local.New(8), dst: f.dst, codes: map[string]int{}, exists: map[string]bool{}, dstDir: map[string]bool{}}
}

func runHk(t *testing.T, env Env, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	env.IsTTY, env.Getenv, env.Now = func() bool { return false }, os.Getenv, time.Now
	code := MainEnv(args, strings.NewReader(""), &out, &errb, env)
	return code, out.String(), errb.String()
}

// hooksFx monta um alvo sftp (a conexão é o fake) com os hooks dados.
func hooksFx(t *testing.T, h map[string]any) (fx, *fakeRunner, Env) {
	t.Helper()
	f := setup(t, func(_ map[string]any, tg map[string]any) {
		tg["type"], tg["host"], tg["user"], tg["hooks"] = "sftp", "h.example", "u", h
	})
	fk := newFake(f)
	return f, fk, Env{Connect: func(context.Context, *config.Target, bool) (transport.Transport, error) { return fk, nil }}
}

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func TestHookOrder(t *testing.T) {
	f, fk, env := hooksFx(t, map[string]any{
		"local":  map[string]any{"before": []string{"echo lb>>order.txt"}, "after": []string{"echo la>>order.txt"}},
		"remote": map[string]any{"before": []string{"rb"}, "after": []string{"ra"}},
	})
	if code, _, errs := runHk(t, env, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	b, _ := os.ReadFile(filepath.Join(f.src, "order.txt"))
	if got := lines(string(b)); !slices.Equal(got, []string{"lb", "la"}) {
		t.Fatalf("order.txt = %q", got)
	}
	rb, ra := "cd '"+f.dst+"' || exit 1; rb", "cd '"+f.dst+"' || exit 1; ra"
	if !slices.Equal(fk.cmds, []string{rb, ra}) || fk.exists[rb] || !fk.exists[ra] {
		t.Fatalf("remotos %q, a.txt existia: %v", fk.cmds, fk.exists)
	}
}

// No 1º deploy o path ainda não existe; o hook roda com "cd <path> || exit 1", então o push cria a pasta antes.
func TestRemoteBeforeFirstDeployCreatesPath(t *testing.T) {
	f, fk, env := hooksFx(t, map[string]any{"remote": map[string]any{"before": []string{"rb"}}})
	if err := os.RemoveAll(f.dst); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := runHk(t, env, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	if len(fk.cmds) != 1 || !fk.dstDir[fk.cmds[0]] {
		t.Fatalf("cmds %q, pasta existia: %v", fk.cmds, fk.dstDir)
	}
	if _, err := os.Stat(f.dst); err != nil {
		t.Fatal(err)
	}
}

func TestPlanCreatesNoPath(t *testing.T) {
	f, _, env := hooksFx(t, map[string]any{"remote": map[string]any{"before": []string{"rb"}}})
	if err := os.RemoveAll(f.dst); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"plan", "local"}, {"push", "local", "--dry-run", "--yes"}} {
		if code, _, errs := runHk(t, env, append(args, "-c", f.cfg)...); code != 0 {
			t.Fatalf("%v: código %d, stderr: %s", args, code, errs)
		}
		if _, err := os.Stat(f.dst); !os.IsNotExist(err) {
			t.Fatalf("%v criou o path: %v", args, err)
		}
	}
}

func TestHooksRunOnEmptyPlan(t *testing.T) {
	f, fk, env := hooksFx(t, map[string]any{"remote": map[string]any{"after": []string{"restart"}}})
	if code, _, errs := runHk(t, env, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("1º push: %d %s", code, errs)
	}
	fk.cmds = nil
	if code, _, errs := runHk(t, env, "push", "local", "-c", f.cfg); code != 1 || !strings.Contains(errs, "push precisa de --yes") {
		t.Fatalf("sem --yes: %d %s", code, errs)
	}
	code, out, errs := runHk(t, env, "push", "local", "--yes", "-c", f.cfg)
	if code != 0 || strings.Contains(out, "Nada a fazer.") || len(fk.cmds) != 1 || !strings.HasSuffix(fk.cmds[0], "restart") {
		t.Fatalf("código %d cmds %q\n%s\n%s", code, fk.cmds, out, errs)
	}
}

func TestEmptyPlanOnlyLocalBefore(t *testing.T) {
	f, _, env := hooksFx(t, map[string]any{"local": map[string]any{"before": []string{"echo x"}}})
	if code, _, errs := runHk(t, env, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("1º push: %d %s", code, errs)
	}
	code, out, errs := runHk(t, env, "push", "local", "-c", f.cfg)
	if code != 0 || !strings.Contains(out, "Nada a fazer.") {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
}

func TestRemoteBeforeFailureSendsNothing(t *testing.T) {
	f, fk, env := hooksFx(t, map[string]any{"remote": map[string]any{"before": []string{"rb"}, "after": []string{"ra"}}})
	fk.codes["rb"] = 1
	if code, _, _ := runHk(t, env, "push", "local", "--yes", "-c", f.cfg); code != 1 {
		t.Fatalf("código %d", code)
	}
	if _, err := os.Stat(filepath.Join(f.dst, "a.txt")); err == nil {
		t.Fatal("enviou apesar do before")
	}
	if len(fk.cmds) != 1 {
		t.Fatalf("cmds %q", fk.cmds)
	}
}

func TestRemoteAfterFailure(t *testing.T) {
	f, fk, env := hooksFx(t, map[string]any{
		"local":  map[string]any{"after": []string{"echo la>>order.txt"}},
		"remote": map[string]any{"after": []string{"a1", "a2"}},
	})
	fk.codes["a1"] = 4
	code, _, errs := runHk(t, env, "push", "local", "--yes", "-c", f.cfg)
	if code != 1 || !strings.Contains(errs, "a1") || !strings.Contains(errs, "(saída 4)") {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(f.dst, "a.txt")); err != nil {
		t.Fatal("a.txt devia estar no destino")
	}
	if len(fk.cmds) != 1 {
		t.Fatalf("cmds %q", fk.cmds)
	}
	if _, err := os.Stat(filepath.Join(f.src, "order.txt")); err == nil {
		t.Fatal("local.after rodou")
	}
	logs, _ := filepath.Glob(filepath.Join(f.stateDir, "*", "deploys.log"))
	if len(logs) != 1 {
		t.Fatalf("logs %v", logs)
	}
	b, _ := os.ReadFile(logs[0])
	last := lines(string(b))
	if l := last[len(last)-1]; !strings.Contains(l, `"hooks_ok":false`) || !strings.Contains(l, `"ok":false`) {
		t.Fatalf("log: %s", l)
	}
}

func TestUploadFailureSkipsAfterHooks(t *testing.T) {
	f, fk, env := hooksFx(t, map[string]any{"remote": map[string]any{"after": []string{"ra"}}})
	fk.failPath = "a.txt"
	if code, _, _ := runHk(t, env, "push", "local", "--yes", "-c", f.cfg); code != 1 {
		t.Fatalf("código %d", code)
	}
	if len(fk.cmds) != 0 {
		t.Fatalf("after rodou: %q", fk.cmds)
	}
}

func TestNoHooksFlag(t *testing.T) {
	f, fk, env := hooksFx(t, map[string]any{
		"local":  map[string]any{"before": []string{"echo lb>>order.txt"}},
		"remote": map[string]any{"before": []string{"rb"}, "after": []string{"ra"}},
	})
	if code, _, errs := runHk(t, env, "push", "local", "--yes", "--no-hooks", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(f.src, "order.txt")); err == nil || len(fk.cmds) != 0 {
		t.Fatalf("hooks rodaram: %q", fk.cmds)
	}
	if _, err := os.Stat(filepath.Join(f.dst, "a.txt")); err != nil {
		t.Fatal("o envio devia acontecer")
	}
}

func TestPlanListsHooksAndRunsNothing(t *testing.T) {
	f, fk, env := hooksFx(t, map[string]any{
		"local":  map[string]any{"before": []string{"echo lb>>order.txt"}},
		"remote": map[string]any{"after": []string{"ra"}},
	})
	code, out, errs := runHk(t, env, "plan", "local", "--json", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("código %d %s", code, errs)
	}
	h := jsonOf(t, out)["plan"].(map[string]any)["hooks"].(map[string]any)
	if got := h["local"].(map[string]any)["before"].([]any); len(got) != 1 || got[0] != "echo lb>>order.txt" {
		t.Fatalf("hooks: %v", h)
	}
	if h["local"].(map[string]any)["after"] == nil || h["remote"].(map[string]any)["before"] == nil {
		t.Fatalf("lista null: %v", h)
	}
	if _, err := os.Stat(filepath.Join(f.src, "order.txt")); err == nil || len(fk.cmds) != 0 {
		t.Fatal("plan executou hooks")
	}
	_, out, errs = runHk(t, env, "plan", "local", "-c", f.cfg)
	if !strings.Contains(out+errs, "o plano não reflete o build") {
		t.Fatalf("sem aviso:\n%s\n%s", out, errs)
	}
}

func TestHookSecretScrubbedText(t *testing.T) {
	f, fk, env := hooksFx(t, map[string]any{"remote": map[string]any{"before": []string{"dump -p${DEP_PW}"}}})
	fk.echo = true
	t.Setenv("DEP_PW", "s3cr3t")
	code, out, errs := runHk(t, env, "push", "local", "--yes", "-c", f.cfg)
	if code != 0 || strings.Contains(out+errs, "s3cr3t") || !strings.Contains(errs, "recebi: ") {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
}

func TestHookSecretScrubbed(t *testing.T) {
	f, fk, env := hooksFx(t, map[string]any{"remote": map[string]any{"before": []string{"dump -p${DEP_PW}"}}})
	fk.echo = true
	t.Setenv("DEP_PW", "s3cr3t")
	code, out, errs := runHk(t, env, "push", "local", "--yes", "--json", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("código %d %s", code, errs)
	}
	if len(fk.cmds) != 1 || !strings.HasSuffix(fk.cmds[0], "dump -ps3cr3t") {
		t.Fatalf("cmds %q", fk.cmds)
	}
	if strings.Contains(out+errs, "s3cr3t") {
		t.Fatalf("vazou:\n%s\n%s", out, errs)
	}
	hs := jsonOf(t, out)["result"].(map[string]any)["hooks"].([]any)
	h := hs[0].(map[string]any)
	if h["command"] != "dump -p${DEP_PW}" || !strings.Contains(h["output"].(string), "***") {
		t.Fatalf("hook: %v", h)
	}
}

func TestPushJSONHooksIsEmptyList(t *testing.T) {
	f := setup(t, nil)
	code, out, errs := run(t, false, "push", "local", "--yes", "--json", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("código %d %s", code, errs)
	}
	if h, ok := jsonOf(t, out)["result"].(map[string]any)["hooks"].([]any); !ok || len(h) != 0 {
		t.Fatalf("result.hooks = %v", jsonOf(t, out)["result"])
	}
}

func TestPushJSONKeepsUploadedWithHooks(t *testing.T) {
	f, _, env := hooksFx(t, map[string]any{"remote": map[string]any{"after": []string{"ra"}}})
	code, out, errs := runHk(t, env, "push", "local", "--yes", "--json", "-c", f.cfg)
	res := pullResult(t, out)
	if up, hs := res["uploaded"].([]any), res["hooks"].([]any); code != 0 || !slices.Contains(up, any("a.txt")) || len(hs) != 1 || hs[0].(map[string]any)["command"] != "ra" {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
}

func TestPushJSONBeforeFailureHasNoPlan(t *testing.T) {
	f, _, env := hooksFx(t, map[string]any{"local": map[string]any{"before": []string{"exit 3"}}})
	code, out, errs := runHk(t, env, "push", "local", "--yes", "--json", "-c", f.cfg)
	m := jsonOf(t, out)
	if p, has := m["plan"]; code != 1 || p != nil || !has {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
	res := pullResult(t, out)
	if hs := res["hooks"].([]any); len(hs) != 1 || hs[0].(map[string]any)["exit_code"] != float64(3) || len(res["uploaded"].([]any)) != 0 {
		t.Fatalf("result: %v", res)
	}
}

// writes é um hook que só escreve s.
func writes(s string) hooks.Exec {
	return func(_ context.Context, _ string, stdout, _ io.Writer) (int, error) {
		_, err := io.WriteString(stdout, s)
		return 0, err
	}
}

func TestRunHooksTextWithoutFinalNewline(t *testing.T) {
	var errb bytes.Buffer
	a := &app{err: &errb, secrets: []string{"s3cr3t"}}
	if _, err := a.runHooks(context.Background(), writes("um\nfim s3cr3t"), false, "local", "after", []string{"x"}, []string{"x"}); err != nil || !strings.HasSuffix(errb.String(), "um\nfim ***\n") {
		t.Fatalf("%v, %q", err, errb.String())
	}
}

// O Output guarda só os últimos 64 KiB: o segredo cortado ao meio no começo deles não seria mascarado.
func TestRunHooksDropsSecretCutInHalf(t *testing.T) {
	const sec = "SEGREDO-LONGO-xq7"
	a := &app{err: io.Discard, secrets: []string{sec}}
	rest := "\n" + strings.Repeat("y", 64<<10-len(sec)) + "fim"
	cut := len(sec+rest) - 64<<10 // quantos bytes do segredo ficam de fora
	res, err := a.runHooks(context.Background(), writes(sec+rest), true, "local", "after", []string{"x"}, []string{"x"})
	if err != nil || len(res) != 1 || cut <= 0 || cut >= len(sec) {
		t.Fatalf("%v, %d resultados, corte em %d", err, len(res), cut)
	}
	if got := res[0].Output; strings.Contains(got, sec[cut:]) || !strings.HasSuffix(got, "yfim") {
		t.Fatalf("%d bytes, começo %q", len(got), got[:min(40, len(got))])
	}
}

func TestRemoteBeforeFailureLogsAndUnlocks(t *testing.T) {
	f, fk, env := hooksFx(t, map[string]any{"remote": map[string]any{"before": []string{"rb"}}})
	fk.codes["rb"] = 1
	if code, _, _ := runHk(t, env, "push", "local", "--yes", "-c", f.cfg); code != 1 {
		t.Fatalf("código %d", code)
	}
	logs, _ := filepath.Glob(filepath.Join(f.stateDir, "*", "deploys.log"))
	if len(logs) != 1 {
		t.Fatalf("logs %v", logs)
	}
	b, _ := os.ReadFile(logs[0])
	if l := string(b); !strings.Contains(l, `"hooks":1`) || !strings.Contains(l, `"hooks_ok":false`) || !strings.Contains(l, `"ok":false`) || !strings.Contains(l, `"uploaded":0`) {
		t.Fatalf("log: %s", l)
	}
	if code, _, errs := runHk(t, env, "push", "local", "--yes", "-c", f.cfg); code == 3 {
		t.Fatalf("lock ficou preso: %s", errs)
	}
}

func TestSecretMultilineScrubbed(t *testing.T) {
	const l1, l2 = "LINHA-UM-xq7", "LINHA-DOIS-xq7"
	t.Setenv("DEP_PW", l1+"\n"+l2)
	for _, js := range []bool{false, true} {
		f, fk, env := hooksFx(t, map[string]any{"remote": map[string]any{"before": []string{"dump -p${DEP_PW}"}}})
		fk.echo = true
		args := []string{"push", "local", "--yes", "-c", f.cfg}
		if js {
			args = append(args, "--json")
		}
		code, out, errs := runHk(t, env, args...)
		if code != 0 || strings.Contains(out+errs, l1) || strings.Contains(out+errs, l2) {
			t.Fatalf("json=%v código %d, vazou:\n%s\n%s", js, code, out, errs)
		}
		if !js && !strings.Contains(errs, "***") {
			t.Fatalf("sem máscara: %s", errs)
		}
	}
}

func TestDryRunRunsNoHooks(t *testing.T) {
	f, fk, env := hooksFx(t, map[string]any{
		"local":  map[string]any{"before": []string{"echo lb>>order.txt"}},
		"remote": map[string]any{"before": []string{"rb"}, "after": []string{"ra"}},
	})
	_, out, errs := runHk(t, env, "push", "local", "--dry-run", "-c", f.cfg)
	if _, err := os.Stat(filepath.Join(f.src, "order.txt")); err == nil || len(fk.cmds) != 0 {
		t.Fatal("dry-run executou hooks")
	}
	if !strings.Contains(out+errs, "o plano não reflete o build") {
		t.Fatal("sem o aviso")
	}
	_, out, errs = runHk(t, env, "push", "local", "--dry-run", "--no-hooks", "-c", f.cfg)
	if strings.Contains(out+errs, "o plano não reflete o build") {
		t.Fatal("aviso com --no-hooks")
	}
}

// Ctrl-C durante a gravação do manifesto: nenhum comando remoto depois dele pode ser despachado.
type cancelOnManifest struct {
	*fakeRunner
	cancel context.CancelFunc
}

func (c *cancelOnManifest) Write(ctx context.Context, p string, r io.Reader, mode uint32) error {
	err := c.fakeRunner.Write(ctx, p, r, mode)
	if strings.Contains(p, "manifest-") {
		c.cancel()
	}
	return err
}

func TestCancelDuringManifestSkipsRemoteAfter(t *testing.T) {
	f, fk, _ := hooksFx(t, map[string]any{"remote": map[string]any{"after": []string{"restart"}}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errb bytes.Buffer
	a := &app{in: strings.NewReader(""), out: &out, err: &errb, env: Env{
		IsTTY: func() bool { return false }, Getenv: os.Getenv, Now: time.Now,
		Connect: func(context.Context, *config.Target, bool) (transport.Transport, error) {
			return &cancelOnManifest{fk, cancel}, nil
		}}}
	err := a.exec(ctx, opts{global: global{config: f.cfg}, cmd: "push", target: "local", yes: true}, newReport("push", "local"))
	if err == nil || len(fk.cmds) != 0 {
		t.Fatalf("err %v, despachados após Ctrl-C: %q", err, fk.cmds)
	}
}

func TestLineWriterForcedFlushKeepsSecretWhole(t *testing.T) {
	const sec = "SEGREDO-LONGO-xq7"
	var errb bytes.Buffer
	a := &app{err: &errb, secrets: []string{sec}}
	lw := &lineWriter{a: a}
	head := strings.Repeat("x", 64<<10-5)
	lw.Write([]byte(head + sec[:5]))
	lw.Write([]byte(sec[5:]))
	lw.Write([]byte(strings.Repeat("y", 64<<10-3) + sec[:5]))
	lw.Write([]byte(sec[5:]))
	lw.flush()
	if got := errb.String(); strings.Contains(got, sec) || strings.Contains(got, sec[:5]) || !strings.Contains(got, "***") {
		t.Fatalf("segredo vazou ou sem máscara: %q", got[len(got)-40:])
	}
}

func TestFilesSourceMissingFailsBeforeLocalBefore(t *testing.T) {
	f := setup(t, func(_ map[string]any, tg map[string]any) {
		tg["files"] = map[string]any{".env": filepath.Join(t.TempDir(), "nao-existe.env")}
		tg["hooks"] = map[string]any{"local": map[string]any{"before": []string{"echo x>marker.txt"}}}
	})
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 2 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(f.src, "marker.txt")); err == nil {
		t.Fatal("local.before rodou apesar do files ausente")
	}
}

func TestTransportWarningsOnEmptyPlanWithHooks(t *testing.T) {
	f, fk, env := hooksFx(t, map[string]any{"remote": map[string]any{"after": []string{"restart"}}})
	fk.warns = []string{"AVISO-DO-TRANSPORTE"}
	if code, _, errs := runHk(t, env, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("1º push: %d %s", code, errs)
	}
	code, _, errs := runHk(t, env, "push", "local", "--yes", "-c", f.cfg) // plano vazio, hook remoto roda
	if code != 0 || strings.Count(errs, "AVISO-DO-TRANSPORTE") != 1 {
		t.Fatalf("código %d stderr: %s", code, errs)
	}
}
