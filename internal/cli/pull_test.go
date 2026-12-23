package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/match"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/internal/pull"
	"github.com/BrendownFerreira/deployer/internal/state"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

type obj = map[string]any

// pullFx: o servidor é f.dst (o dublê do hooks_test), o projeto é f.src, e /in/ já está fora do push.
func pullFx(t *testing.T, pull map[string]any) (fx, *fakeRunner, Env) {
	t.Helper()
	return pullFxWith(t, pull, nil)
}

// pullFxWith deixa o teste mexer no config antes de ele ser confiado.
func pullFxWith(t *testing.T, pull map[string]any, mutate func(cfg, tg map[string]any)) (fx, *fakeRunner, Env) {
	t.Helper()
	f := setup(t, func(cfg, tg map[string]any) {
		cfg["exclude"] = []string{"/in/"}
		tg["type"], tg["host"], tg["user"], tg["pull"] = "sftp", "h.example", "u", pull
		if mutate != nil {
			mutate(cfg, tg)
		}
	})
	fk := newFake(f)
	return f, fk, Env{Connect: func(context.Context, *config.Target, bool) (transport.Transport, error) { return fk, nil }}
}

// oddServer muda o que o dublê responde às consultas do pull.
type oddServer struct {
	*fakeRunner
	follow  func(p string) error
	list    func(root string, in []transport.Info) ([]transport.Info, error)
	noMTime bool
	asked   []string
}

func (s *oddServer) env() Env {
	return Env{Connect: func(context.Context, *config.Target, bool) (transport.Transport, error) { return s, nil }}
}

func (s *oddServer) Caps() transport.Caps {
	c := s.fakeRunner.Caps()
	c.MTime = c.MTime && !s.noMTime
	return c
}

func (s *oddServer) Follow(ctx context.Context, p string) (transport.Info, error) {
	s.asked = append(s.asked, p)
	if s.follow != nil {
		if err := s.follow(p); err != nil {
			return transport.Info{}, err
		}
	}
	return s.fakeRunner.Follow(ctx, p)
}

func (s *oddServer) List(ctx context.Context, root string, prune func(string, bool) bool) ([]transport.Info, error) {
	out, err := s.fakeRunner.List(ctx, root, prune)
	if s.noMTime {
		for i := range out {
			out[i].HasMTime, out[i].MTime = false, time.Time{}
		}
	}
	if err == nil && s.list != nil {
		return s.list(root, out)
	}
	return out, err
}

var day = time.Date(2026, 12, 20, 10, 30, 0, 0, time.Local)

// put cria rel no servidor, com a data n dias depois de day.
func put(t *testing.T, f fx, rel, body string, n int) {
	t.Helper()
	p := filepath.Join(filepath.FromSlash(f.dst), filepath.FromSlash(rel))
	write(t, p, body)
	when := day.AddDate(0, 0, n)
	if err := os.Chtimes(p, when, when); err != nil {
		t.Fatal(err)
	}
}

// inSync copia rel da origem name para cá e grava o registro, como um pull anterior deixaria.
func inSync(t *testing.T, f fx, name, rel string) {
	t.Helper()
	cfg, err := config.Load(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	tg, srcs, err := cfg.PullTarget("local", []string{name})
	if err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(filepath.FromSlash(f.dst), srcs[0].Path, rel)
	body, err := os.ReadFile(remote)
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(f.src, srcs[0].To)
	write(t, filepath.Join(dest, rel), string(body))
	there, _ := os.Stat(remote)
	here, _ := os.Stat(filepath.Join(dest, rel))
	dir, err := paths.StateDir()
	if err != nil {
		t.Fatal(err)
	}
	reg := pull.OpenRegistry(dir, pull.KeyOf(f.cfg, tg, dest, srcs[0]))
	reg.Set(rel, pull.Rec{Size: there.Size(), MTime: there.ModTime(), LocalSize: here.Size(), LocalMTime: here.ModTime()})
	if err := reg.Save(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// tree lista os arquivos e as pastas de dir.
func tree(t *testing.T, dir string) (out []string) {
	t.Helper()
	if err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		out = append(out, p)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// wantUntouched confere, no fim do teste, que o projeto segue como estava e que não há registro gravado.
func wantUntouched(t *testing.T, f fx) func() {
	t.Helper()
	before := tree(t, f.src)
	return func() {
		t.Helper()
		if now := tree(t, f.src); !slices.Equal(now, before) {
			t.Errorf("o projeto mudou: %q", now)
		}
		dir, _ := paths.StateDir()
		if _, err := os.Stat(filepath.Join(dir, "pull")); !os.IsNotExist(err) {
			t.Errorf("gravou registro: %v", err)
		}
	}
}

// wantAll confere que s tem cada um dos trechos.
func wantAll(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Errorf("falta %q em:\n%s", p, s)
		}
	}
}

func pullPlan(t *testing.T, out string) (sources, files []obj, plan obj) {
	t.Helper()
	plan = jsonOf(t, out)["plan"].(obj)
	for _, s := range plan["sources"].([]any) {
		sources = append(sources, s.(obj))
	}
	for _, f := range plan["files"].([]any) {
		files = append(files, f.(obj))
	}
	return sources, files, plan
}

func dbAndLogs(t *testing.T) (fx, *fakeRunner, Env) {
	t.Helper()
	f, fk, env := pullFx(t, obj{
		"db":   obj{"path": "backups/db", "to": "in/db", "latest": 1},
		"logs": obj{"path": "logs", "to": "in/logs"},
	})
	put(t, f, "backups/db/20.sql", "um", 0)
	put(t, f, "backups/db/21.sql", "dois", 1)
	put(t, f, "backups/db/22.sql", "tres!", 2)
	put(t, f, "logs/a.log", "linha", 0)
	return f, fk, env
}

func TestPullDryRunText(t *testing.T) {
	f, _, env := dbAndLogs(t)
	check := wantUntouched(t, f)
	code, out, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	wantAll(t, out, "db: backups/db -> in/db (1 de 3; --all mostra todos)\n  + 22.sql  5 B  22/12/2026 10:30\n",
		"logs: logs -> in/logs (1 de 1)\n  + a.log  5 B  20/12/2026 10:30\n", "A baixar: 2 arquivos, 10 B\n")
	check()
	if _, out, _ = runHk(t, env, "pull", "local", "db", "--all", "--dry-run", "-c", f.cfg); !strings.Contains(out, "in/db (3 de 3)") {
		t.Fatalf("--all:\n%s", out)
	}
	if _, out, _ = runHk(t, env, "pull", "local", "logs/a.log", "--dry-run", "-c", f.cfg); !strings.Contains(out, "A baixar: 1 arquivo, 5 B\n") || strings.Contains(out, "db:") {
		t.Fatalf("só o pedido:\n%s", out)
	}
}

func TestPullDryRunJSON(t *testing.T) {
	f, _, env := dbAndLogs(t)
	code, out, errs := runHk(t, env, "pull", "local", "--dry-run", "--json", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	m := jsonOf(t, out)
	if r, has := m["result"]; m["command"] != "pull" || m["format"] != float64(1) || r != nil || !has {
		t.Fatalf("envelope: %s", out)
	}
	srcs, files, plan := pullPlan(t, out)
	keys := slices.Sorted(maps.Keys(srcs[0]))
	if want := []string{"available_bytes", "available_files", "hooks", "name", "path", "same", "state", "to"}; !slices.Equal(keys, want) {
		t.Fatalf("campos de sources[0]: %q", keys)
	}
	if srcs[0]["name"] != "db" || srcs[0]["state"] != "ok" || srcs[0]["available_files"] != float64(3) || srcs[0]["available_bytes"] != float64(11) {
		t.Fatalf("sources[0]: %v", srcs[0])
	}
	want := obj{"source": "db", "path": "22.sql", "size": float64(5), "mtime": day.AddDate(0, 0, 2).UTC().Format(time.RFC3339), "action": "download"}
	if len(files) != 2 || !maps.Equal(files[0], want) {
		t.Fatalf("files: %v", files)
	}
	if plan["download_files"] != float64(2) || plan["download_bytes"] != float64(10) {
		t.Fatalf("totais: %v", plan)
	}
}

func TestPullPlanLines(t *testing.T) {
	f, _, env := pullFx(t, obj{
		"db":   obj{"path": "db", "to": "in/db", "latest": 1},
		"logs": obj{"path": "logs", "to": "in/logs"},
	})
	put(t, f, "db/1.sql", "x", 0)
	inSync(t, f, "db", "1.sql")
	for name, body := range map[string]string{"conflito.log": "do servidor", "igual.log": "1234", "novo.log": "novo!!", "HEAD": "ref"} {
		put(t, f, "logs/"+name, body, 0)
	}
	write(t, filepath.Join(f.src, "in/logs/igual.log"), "abcd")
	write(t, filepath.Join(f.src, "in/logs/conflito.log"), "meu")
	args := []string{"pull", "local", "--dry-run", "-c", f.cfg}
	code, out, errs := runHk(t, env, args...)
	if code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	wantAll(t, out,
		"in/db (1 de 1; 1 em dia)\n  = 1.sql  1 B  20/12/2026 10:30  em dia\n",
		"  ! HEAD  com um arquivo HEAD, o git trataria a pasta como repositório\n",
		"  ! conflito.log  11 B  existe aqui, sem registro e com outro tamanho; --force sobrescreve\n",
		"  ? igual.log  4 B  existe aqui, sem registro; será comparado\n",
		"  + novo.log  6 B  20/12/2026 10:30\n",
		"A baixar: 2 arquivos, 10 B. Conflitos: 1. Recusados: 1\n")
	_, out, _ = runHk(t, env, append(args, "--json")...)
	if _, _, plan := pullPlan(t, out); plan["download_files"] != float64(2) || plan["download_bytes"] != float64(10) {
		t.Fatalf("totais: %v", plan)
	}
	// uma pasta no lugar do arquivo: o --force não a cobre, e o plano não pode sugeri-lo
	if err := os.MkdirAll(filepath.Join(f.src, "in/logs/novo.log"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, out, _ = runHk(t, env, "pull", "local", "logs", "--force", "--dry-run", "-c", f.cfg)
	wantAll(t, out, "  ! novo.log  existe aqui e não é um arquivo comum\n",
		"  ! conflito.log  11 B  existe aqui, sem registro e com outro tamanho; será sobrescrito\n", "A baixar: 2 arquivos, 15 B. Conflitos: 1. ")
}

func TestPullListLimit(t *testing.T) {
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in"}})
	for i := range listLimit + 5 {
		put(t, f, fmt.Sprintf("logs/d%02d/x.log", i), "x", 0)
	}
	put(t, f, "logs/z.log", "do servidor", 0)
	write(t, filepath.Join(f.src, "in/z.log"), "meu")
	args := []string{"pull", "local", "--dry-run", "-c", f.cfg}
	_, out, errs := runHk(t, env, args...)
	if strings.Count(out, "\n  + ") != listLimit || !strings.Contains(out, "  ... e mais 5 (use -v") || !strings.Contains(out, "  ! z.log") {
		t.Fatalf("limite:\n%s\n%s", out, errs)
	}
	if _, out, _ = runHk(t, env, append(args, "-v")...); strings.Count(out, "\n  + ") != listLimit+5 || strings.Contains(out, "e mais") {
		t.Fatalf("-v:\n%s", out)
	}
	rawRewrite(t, f, func(cfg obj) { cfg["exclude"] = []string{} }) // agora cada pasta nova é uma linha a menos no exclude
	trustCfg(t, f.cfg)
	code, _, errs := runHk(t, env, args...)
	if code != 2 || strings.Count(errs, "\n  \"/in/") != listLimit || !strings.Contains(errs, "... e mais ") {
		t.Fatalf("limite do exclude: %d\n%s", code, errs)
	}
}

func TestPullJSONNoMTime(t *testing.T) {
	f, fk, _ := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}})
	put(t, f, "logs/a.log", "x", 0)
	code, out, errs := runHk(t, (&oddServer{fakeRunner: fk, noMTime: true}).env(), "pull", "local", "--dry-run", "--json", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	_, files, _ := pullPlan(t, out)
	if v, has := files[0]["mtime"]; !has || v != nil {
		t.Fatalf("mtime: %v", files[0])
	}
	wantAll(t, out, "a detecção de divergência neste alvo é só por tamanho")
}

func TestPullDryRunShowsRawCommands(t *testing.T) {
	t.Setenv("X", "segredo")
	f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": obj{
		"local":  obj{"before": []string{"echo lb ${X}>marca.txt"}, "after": []string{"echo la"}},
		"remote": obj{"before": []string{"rb ${X}"}, "after": []string{"ra ${X}"}},
	}}})
	check := wantUntouched(t, f)
	args := []string{"pull", "local", "--dry-run", "-c", f.cfg}
	code, out, errs := runHk(t, env, args...)
	if code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	wantAll(t, out, "Comandos:\n  > dump [local] antes: echo lb ${X}>marca.txt\n  > dump [remoto] antes: rb ${X}\n"+
		"  > dump [remoto] depois: ra ${X}\n  > dump [local] depois: echo la\n")
	_, js, jerrs := runHk(t, env, append(args, "--json")...)
	srcs, _, _ := pullPlan(t, js)
	if h := srcs[0]["hooks"].(obj)["remote"].(obj)["before"].([]any); len(h) != 1 || h[0] != "rb ${X}" {
		t.Fatalf("hooks: %v", srcs[0])
	}
	if strings.Contains(out+errs+js+jerrs, "segredo") || len(fk.cmds) != 0 {
		t.Fatalf("vazou ou rodou %q:\n%s%s%s%s", fk.cmds, out, errs, js, jerrs)
	}
	check()
}

func TestPullEscapesServerNames(t *testing.T) {
	f, fk, _ := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}})
	put(t, f, "logs/a.log", "x", 0)
	names := []string{"a\nfalso", "a\x1b[2Jb"}
	srv := &oddServer{fakeRunner: fk, list: func(string, []transport.Info) (out []transport.Info, _ error) {
		for _, n := range names {
			out = append(out, transport.Info{Path: n, Size: 1})
		}
		return append(out, transport.Info{Path: "link\nfalso\x1b", Symlink: true}), nil
	}}
	args := []string{"pull", "local", "--dry-run", "-c", f.cfg}
	code, out, errs := runHk(t, srv.env(), args...)
	if code != 0 || strings.Contains(out+errs, "\x1b") || slices.ContainsFunc(lines(out+errs), func(l string) bool { return strings.HasPrefix(l, "falso") }) {
		t.Fatalf("código %d\n%q\n%q", code, out, errs)
	}
	wantAll(t, out, `a\x0afalso`)
	_, out, _ = runHk(t, srv.env(), append(args, "--json")...)
	if _, files, _ := pullPlan(t, out); files[0]["path"] != names[0] || files[1]["path"] != names[1] {
		t.Fatalf("o JSON traz o nome cru: %v", files)
	}
}

func TestPullStates(t *testing.T) {
	before := obj{"remote": obj{"before": []string{"rb"}}}
	f, _, env := pullFx(t, obj{
		"boa":     obj{"path": "boa", "to": "in/boa"},
		"criada":  obj{"path": "criada", "to": "in/criada", "hooks": before},
		"some":    obj{"path": "some", "to": "in/some"},
		"zvazia":  obj{"path": "vazia", "to": "in/vazia"},
		"zzoutra": obj{"path": "boa/x", "to": "in/x"},
	})
	put(t, f, "boa/x", "x", 0)
	if err := os.MkdirAll(filepath.Join(f.dst, "vazia"), 0o755); err != nil {
		t.Fatal(err)
	}
	args := []string{"pull", "local", "--dry-run", "-c", f.cfg}
	code, out, errs := runHk(t, env, append(args, "--json")...)
	srcs, files, plan := pullPlan(t, out)
	var states []any
	for _, s := range srcs {
		states = append(states, s["state"])
	}
	if want := []any{"ok", "created_by_hook", "error", "ok", "ok"}; code != 1 || !slices.Equal(states, want) {
		t.Fatalf("código %d, estados %v", code, states)
	}
	if srcs[2]["error"] != "não existe no servidor" || srcs[3]["available_files"] != float64(0) || len(files) != 2 || plan["download_files"] != float64(2) {
		t.Fatalf("plano: %s", out)
	}
	wantAll(t, errs, "falha (source) some: não existe no servidor\n")
	wantAll(t, out, "origem zvazia vazia\"")
	code, out, errs = runHk(t, env, args...)
	if code != 1 {
		t.Fatalf("código %d", code)
	}
	wantAll(t, out, "boa: boa -> in/boa (1 de 1)\n", "criada: criada -> in/criada (ainda não existe; o before a cria)\n", "zzoutra: boa/x -> in/x (1 de 1)\n  + x  1 B")
	wantAll(t, errs, "falha (source) some: não existe no servidor\n", "aviso: origem zvazia vazia\n")
}

// O os.Root diz só "path escapes from parent": o texto daqui precisa dizer o que fazer.
func TestPullLinkedDest(t *testing.T) {
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}})
	put(t, f, "logs/a.log", "x", 0)
	if err := os.MkdirAll(filepath.Join(f.src, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir(t, filepath.Join(f.src, "real"), filepath.Join(f.src, "in"))
	code, _, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg)
	if code != 1 || !strings.Contains(errs, "falha (source) logs: o destino in/logs passa por um link") || strings.Contains(errs, "escapes") {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
}

// pullCtx roda o pull com um ctx que o teste controla.
func pullCtx(ctx context.Context, env Env, o opts) (code int, rep *report, errs string) {
	var out, errb bytes.Buffer
	env.IsTTY, env.Getenv, env.Now = func() bool { return false }, os.Getenv, time.Now
	a := &app{in: strings.NewReader(""), out: &out, err: &errb, env: env}
	rep = newReport("pull", o.target)
	code = a.finish(rep, o.global, a.pull(ctx, o, rep))
	return code, rep, errb.String()
}

func TestPullListingStops(t *testing.T) {
	for _, dry := range []bool{true, false} {
		for _, how := range []string{"Follow", "List", "cancelado"} {
			f, fk, _ := pullFx(t, obj{"a": obj{"path": "a", "to": "in/a"}, "b": obj{"path": "b", "to": "in/b"}})
			put(t, f, "a/x", "x", 0)
			put(t, f, "b/x", "x", 0)
			check := wantUntouched(t, f)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			down := transport.Lost(errors.New("cabo fora"))
			srv := &oddServer{fakeRunner: fk}
			want := "cabo fora"
			switch how {
			case "Follow":
				srv.follow = func(string) error { return down }
			case "List":
				srv.list = func(string, []transport.Info) ([]transport.Info, error) { return nil, down }
			default:
				want = "cancelado"
				srv.follow = func(string) error { cancel(); return errors.New("EOF") }
			}
			code, rep, errs := pullCtx(ctx, srv.env(), opts{global: global{config: f.cfg}, cmd: "pull", target: "local", dryRun: dry})
			if code != 1 || !strings.Contains(rep.Error, want) || len(srv.asked) != 1 || rep.Plan != nil {
				t.Errorf("%s, dry-run %v: código %d, %q, consultas %q\n%s", how, dry, code, rep.Error, srv.asked, errs)
			}
			check()
		}
	}
}

func TestPullSameListing(t *testing.T) {
	f, _, env := pullFx(t, obj{
		"db":   obj{"path": "db", "to": "in/db", "latest": 2},
		"logs": obj{"path": "logs", "to": "in/logs"},
	})
	put(t, f, "db/1.sql", "x", 0)
	put(t, f, "logs/a.log", "y", 0)
	inSync(t, f, "db", "1.sql")
	inSync(t, f, "logs", "a.log")
	args := []string{"--dry-run", "-c", f.cfg}
	code, out, errs := runHk(t, env, append([]string{"pull", "local", "--json"}, args...)...)
	srcs, files, plan := pullPlan(t, out)
	if code != 0 || len(files) != 1 || files[0]["source"] != "db" || files[0]["action"] != "same" || srcs[1]["same"] != float64(1) || plan["download_files"] != float64(0) {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
	_, out, _ = runHk(t, env, append([]string{"pull", "local", "logs/a.log", "--json"}, args...)...)
	if _, files, _ = pullPlan(t, out); len(files) != 1 || files[0]["action"] != "same" {
		t.Fatalf("pedida por caminho: %s", out)
	}
	_, out, _ = runHk(t, env, append([]string{"pull", "local"}, args...)...)
	if !strings.HasSuffix(out, "\nNada a baixar.\n") || strings.Contains(out, "a.log") {
		t.Fatalf("texto:\n%s", out)
	}
}

func TestPullForceDryRun(t *testing.T) {
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}})
	put(t, f, "logs/a.log", "do servidor", 0)
	put(t, f, "logs/b.log", "1234", 0)
	write(t, filepath.Join(f.src, "in/logs/a.log"), "meu")
	write(t, filepath.Join(f.src, "in/logs/b.log"), "abcd")
	args := []string{"pull", "local", "logs", "--dry-run", "--json", "-c", f.cfg}
	_, out, _ := runHk(t, env, args...)
	_, files, _ := pullPlan(t, out)
	if _, has := files[0]["overwrites"]; files[0]["action"] != "conflict" || files[0]["reason"] == nil || has {
		t.Fatalf("sem --force: %v", files)
	}
	code, out, errs := runHk(t, env, append(args, "--force")...)
	_, files, _ = pullPlan(t, out)
	if _, has := files[0]["reason"]; code != 0 || files[0]["action"] != "download" || files[0]["overwrites"] != true || has {
		t.Fatalf("código %d, %v, stderr: %s", code, files, errs)
	}
	if _, has := files[1]["overwrites"]; files[1]["action"] != "verify" || has {
		t.Fatalf("verify: %v", files[1])
	}
}

func TestPullUsageErrors(t *testing.T) {
	f, _, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": obj{"remote": obj{"before": []string{"rb"}}}}})
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{nil, 2, "pull espera ao menos 1 argumento(s), recebeu 0"},
		{[]string{"local", "nada"}, 2, `origem "nada" não existe (origens: dump)`},
		{[]string{"local", "--force"}, 2, "--force exige ao menos uma origem"},
		{[]string{"local", "dump/x"}, 2, `origem "dump" tem hooks: peça a origem inteira`},
		{[]string{"local", "dump/"}, 0, ""},
	} {
		code, _, errs := runHk(t, env, append(append([]string{"pull"}, c.args...), "--dry-run", "-c", f.cfg)...)
		if code != c.code || !strings.Contains(errs, c.want) {
			t.Errorf("%q: código %d, stderr: %s", c.args, code, errs)
		}
	}
}

func TestPullBadExclude(t *testing.T) {
	t.Setenv("V", "segredo-[x")
	logs := obj{"path": "logs", "to": "in/logs"}
	other := func(pattern string) func(cfg, tg map[string]any) {
		return func(cfg, _ map[string]any) {
			cfg["targets"].(obj)["outro"] = obj{"type": "local", "path": "../outro", "exclude": []string{pattern}}
		}
	}
	for _, c := range []struct {
		pull   obj
		mutate func(cfg, tg map[string]any)
		want   []string
	}{
		{obj{"logs": obj{"path": "logs", "to": "in/logs", "exclude": []string{"["}}}, nil, []string{`alvo "local": origem "logs": `}},
		{obj{"logs": logs}, other("["), []string{`alvo "outro"`}},
		{obj{"logs": logs}, other("${V}"), []string{`alvo "outro"`, "exclude[0]"}},
	} {
		f, _, env := pullFxWith(t, c.pull, c.mutate)
		n := 0
		env.Connect = func(context.Context, *config.Target, bool) (transport.Transport, error) {
			n++
			return nil, errors.New("conectou")
		}
		code, out, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg)
		if code != 2 || n != 0 || strings.Contains(out+errs, "segredo") {
			t.Errorf("código %d, conexões %d\n%s\n%s", code, n, out, errs)
		}
		wantAll(t, errs, c.want...)
	}
}

func TestPullNeedsTrust(t *testing.T) {
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}})
	n := 0
	env.Connect = func(context.Context, *config.Target, bool) (transport.Transport, error) {
		n++
		return nil, errors.New("conectou")
	}
	untrust(t)
	if code, _, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg); code != 2 || n != 0 || !strings.Contains(errs, "não confiável") {
		t.Fatalf("código %d, conexões %d, stderr: %s", code, n, errs)
	}
}

// lockFile grava a trava de outro push, com a idade dada.
func lockFile(t *testing.T, f fx, age time.Duration) {
	t.Helper()
	cfg, err := config.Load(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	li, _ := json.Marshal(state.LockInfo{Host: "outra-maquina", PID: 4242, Time: time.Now().UTC().Add(-age), Token: "x"})
	write(t, filepath.Join(f.stateDir, state.TargetID(cfg.Targets["local"]), "lock"), string(li))
}

func TestPullLock(t *testing.T) {
	f, fk, env := pullFx(t, obj{
		"dump": obj{"path": "dump", "to": "in/dump", "hooks": obj{"remote": obj{"after": []string{"ra"}}}},
		"logs": obj{"path": "logs", "to": "in/logs"},
	})
	put(t, f, "dump/x", "x", 0)
	put(t, f, "logs/x", "x", 0)
	const who = "alvo em uso por outra-maquina (pid 4242) desde"
	lockFile(t, f, 0)
	code, _, errs := runHk(t, env, "pull", "local", "--yes", "-c", f.cfg)
	if code != 3 || len(fk.cmds) != 0 || strings.Contains(errs, "logs") {
		t.Fatalf("código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
	wantAll(t, errs, "erro: "+who, "dump", "peça as outras pelo nome")
	for _, age := range []time.Duration{0, 31 * time.Minute} {
		lockFile(t, f, age)
		if code, _, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg); code != 0 || !strings.Contains(errs, "aviso: ") || !strings.Contains(errs, who) {
			t.Fatalf("idade %v: código %d, stderr: %s", age, code, errs)
		}
	}
}

func TestPullLeak(t *testing.T) {
	for _, dry := range []bool{true, false} {
		f, _, env := pullFxWith(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}}, func(cfg, tg map[string]any) {
			cfg["exclude"] = []string{}
			tg["exclude"] = []string{"/in/"}
			cfg["targets"].(obj)["outro"] = obj{"type": "local", "path": "../outro"}
		})
		put(t, f, "logs/a.log", "x", 0)
		check := wantUntouched(t, f)
		args := []string{"pull", "local", "--yes", "-c", f.cfg}
		if dry {
			args = append(args, "--dry-run")
		}
		code, out, errs := runHk(t, env, args...)
		if code != 2 {
			t.Fatalf("código %d, stderr: %s", code, errs)
		}
		wantAll(t, out, "  + a.log") // o plano sai antes do erro
		wantAll(t, errs, "erro: o próximo push para \"outro\" enviaria o que veio do servidor; acrescente ao exclude do deployer.json:\n  \"/in/\"\n",
			"excluir do push não apaga nada no servidor")
		_, out, _ = runHk(t, env, append(args, "--json")...)
		if m := jsonOf(t, out); m["plan"] == nil || !strings.Contains(m["error"].(string), "\n  \"/in/\"\n") {
			t.Fatalf("json: %s", out)
		}
		check()
	}
}

// A linha é colada no deployer.json: um "\[" cru ali seria JSON inválido.
func TestPullLeakLineIsJSON(t *testing.T) {
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "n[1]"}})
	put(t, f, "logs/a.log", "x", 0)
	_, _, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg)
	wantAll(t, errs, `  "/n\\[1\\]/"`+"\n")
}

func TestPullLeakFilesDoesNotCount(t *testing.T) {
	f, _, env := pullFxWith(t, obj{"logs": obj{"path": "logs", "to": "in"}}, func(cfg, tg map[string]any) {
		cfg["exclude"] = []string{}
		tg["files"] = obj{"in/a.log": "a.txt"}
	})
	put(t, f, "logs/a.log", "x", 0)
	if err := os.MkdirAll(filepath.Join(f.src, "in"), 0o755); err != nil {
		t.Fatal(err)
	}
	check := wantUntouched(t, f)
	code, _, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg)
	if code != 2 || !strings.Contains(errs, `"/in/"`) {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	check()
}

func TestPullLeakUndefinedExclude(t *testing.T) {
	for _, c := range []struct {
		source string
		code   int
	}{{".", 2}, {"app", 0}} {
		f, _, env := pullFxWith(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}}, func(cfg, _ map[string]any) {
			cfg["source"] = c.source
			cfg["targets"].(obj)["outro"] = obj{"type": "local", "path": "../outro", "exclude": []string{"${FALTA}"}}
		})
		put(t, f, "logs/a.log", "x", 0)
		code, _, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg)
		if code != c.code {
			t.Fatalf("source %q: código %d, stderr: %s", c.source, code, errs)
		}
		if code == 2 {
			wantAll(t, errs, `alvo "outro"`, "FALTA")
		}
	}
}

func TestPullLeakBeforeHook(t *testing.T) {
	hk := obj{"remote": obj{"before": []string{"rb"}}}
	f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "fora/dump", "hooks": hk}})
	code, _, errs := runHk(t, env, "pull", "local", "--yes", "-c", f.cfg)
	if code != 2 || len(fk.cmds) != 0 || !strings.Contains(errs, `"/fora/"`) {
		t.Fatalf("código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
	f, fk, env = pullFxWith(t, obj{"dump": obj{"path": "dump", "to": "app", "hooks": hk}}, func(cfg, _ map[string]any) { cfg["source"] = "app" })
	code, _, errs = runHk(t, env, "pull", "local", "--yes", "-c", f.cfg)
	if code != 2 || len(fk.cmds) != 0 {
		t.Fatalf("código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
	wantAll(t, errs, `origem "dump": to é a própria pasta source`)
}

// Leaks não recebe ctx e pode levar segundos: um Ctrl-C durante ela não pode sair como erro de exclude.
func TestPullLeakCancelled(t *testing.T) {
	dir := t.TempDir()
	src := &pull.Source{Cfg: &config.PullSource{Name: "dump", To: "in"}, State: pull.StateHook}
	m, err := match.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	check := func() error {
		return checkLeaks(ctx, &config.Config{Dir: dir, Source: dir}, []*pull.Source{src}, []pull.PushExclude{{Target: "x", M: m}}, false)
	}
	if err := check(); !errors.Is(err, config.ErrConfig) {
		t.Fatalf("sem cancelar: %v", err)
	}
	cancel()
	if err := check(); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelado: %v", err)
	}
}

func TestPullIgnoresPushParts(t *testing.T) {
	f, _, env := pullFxWith(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}}, func(cfg, tg map[string]any) {
		cfg["source"] = "nao-existe"
		tg["files"] = obj{".env": "sumiu.env"}
		tg["hooks"] = obj{"remote": obj{"before": []string{"do-push ${NAO_DEFINIDA}"}}}
	})
	put(t, f, "logs/a.log", "x", 0)
	code, out, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg)
	if code != 0 || strings.Contains(out, "do-push") || strings.Contains(out, "Comandos:") {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
}

func TestPullLatestWarnsAboutAfter(t *testing.T) {
	for _, after := range [][]string{{"ra"}, {}} {
		f, _, env := pullFx(t, obj{"db": obj{"path": "db", "to": "in/db", "latest": 1, "hooks": obj{"remote": obj{"after": after}}}})
		for i := range 3 {
			put(t, f, fmt.Sprintf("db/%d.sql", i), "x", i)
		}
		code, _, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg)
		if code != 0 || strings.Contains(errs, "origem db: 2 arquivos não serão baixados, e hooks.remote.after pode apagá-los") != (len(after) > 0) {
			t.Fatalf("after %q: código %d, stderr: %s", after, code, errs)
		}
	}
}

func TestPullEmptyFTP(t *testing.T) {
	t.Setenv("PW", "x")
	f, _, env := pullFxWith(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}}, func(_, tg map[string]any) {
		tg["type"], tg["password_env"] = "ftp", "PW"
	})
	if err := os.MkdirAll(filepath.Join(f.dst, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, out, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg); code != 0 || !strings.Contains(errs, "aviso: origem logs vazia ou sem permissão\n") {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
}

func TestPullSkippedLinks(t *testing.T) {
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}})
	put(t, f, "logs/a.log", "x", 0)
	linkDir(t, f.src, filepath.Join(f.dst, "logs", "atalho"))
	code, _, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg)
	if code != 0 || !strings.Contains(errs, "aviso: link ou arquivo especial pulado: logs/atalho\n") {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
}

func TestPullGitWarning(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sem git")
	}
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}, "um": obj{"path": "logs/a.log", "to": "in/um.log"}})
	put(t, f, "logs/a.log", "x", 0)
	git := func(args ...string) {
		t.Helper()
		if o, err := exec.Command("git", append([]string{"-C", f.src}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(string(o))
		}
	}
	args := []string{"pull", "local", "--dry-run", "-c", f.cfg}
	git("init", "-q")
	_, _, errs := runHk(t, env, args...)
	wantAll(t, errs, ".gitignore: /in/logs/\n", ".gitignore: /in/um.log\n")
	write(t, filepath.Join(f.src, ".gitignore"), "/in/\n")
	if _, _, errs = runHk(t, env, args...); strings.Contains(errs, "gitignore") {
		t.Fatalf("ignorado: %s", errs)
	}
	git("update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+",in") // submódulo: o git recusa a pergunta
	if code, _, errs := runHk(t, env, args...); code != 0 || strings.Count(errs, "não deu para conferir o .gitignore") != 1 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
}

func TestPullDestRefused(t *testing.T) {
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": ".git/x"}})
	n := 0
	env.Connect = func(context.Context, *config.Target, bool) (transport.Transport, error) {
		n++
		return nil, errors.New("conectou")
	}
	if code, _, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg); code != 2 || n != 0 || !strings.Contains(errs, `origem "logs"`) {
		t.Fatalf("código %d, conexões %d, stderr: %s", code, n, errs)
	}
}

func TestSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 512: "512 B", 1023: "1023 B", 1024: "1,0 KB", 90112: "88,0 KB", 1<<20 - 1: "1,0 MB",
		4508876: "4,3 MB", 133169152: "127,0 MB", 5 << 30: "5,0 GB", 1 << 40: "1,0 TB"} {
		if got := size(n); got != want {
			t.Errorf("size(%d) = %q, quero %q", n, got, want)
		}
	}
}
