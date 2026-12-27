package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/match"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/internal/pull"
	"github.com/BrendownFerreira/deployer/internal/state"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/local"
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
	fetch   func(ctx context.Context, name string) error // antes do Fetch de verdade; erro o substitui
	mu      sync.Mutex
	fetched []string // caminhos relativos ao alvo
}

func (s *oddServer) Fetch(ctx context.Context, p string, want transport.Info, dst transport.Sink) (bool, error) {
	name := strings.TrimPrefix(p, s.dst+"/")
	s.mu.Lock()
	s.fetched = append(s.fetched, name)
	s.mu.Unlock()
	if s.fetch != nil {
		if err := s.fetch(ctx, name); err != nil {
			return false, err
		}
	}
	return s.fakeRunner.Fetch(ctx, p, want, dst)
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
		"  ? igual.log  4 B  existe aqui com o mesmo tamanho; será comparado\n",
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
	wantAll(t, out, "  ! novo.log  existe aqui e não é um arquivo comum; mova ou apague o que está no caminho\n",
		"  ? igual.log  4 B  existe aqui com o mesmo tamanho; será comparado e, se for diferente, sobrescrito\n",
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
	for _, c := range []struct{ rel, cut string }{ // o d00 fica acima do corte e não conta
		{"d00/x.log", "e mais 5 (use"}, {"d23/x.log", "e mais 5, 1 substitui arquivo daqui (use"}, {"d24/x.log", "e mais 5, 2 substituem arquivos daqui (use"},
	} {
		inSync(t, f, "logs", c.rel)
		put(t, f, "logs/"+c.rel, "mudou", 1)
		if _, out, _ = runHk(t, env, args...); !strings.Contains(out, "  ... "+c.cut) {
			t.Errorf("%s: falta %q em:\n%s", c.rel, c.cut, out)
		}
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
	if _, has := files[1]["overwrites"]; files[1]["action"] != "verify" || has {
		t.Fatalf("verify sem --force: %v", files[1])
	}
	code, out, errs := runHk(t, env, append(args, "--force")...)
	_, files, _ = pullPlan(t, out)
	if _, has := files[0]["reason"]; code != 0 || files[0]["action"] != "download" || files[0]["overwrites"] != true || has {
		t.Fatalf("código %d, %v, stderr: %s", code, files, errs)
	}
	if files[1]["action"] != "verify" || files[1]["overwrites"] != true {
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

// A linha é colada no deployer.json: um "\[" cru ali seria JSON inválido, e um "\u0026" ninguém reconhece.
func TestPullLeakLineIsJSON(t *testing.T) {
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "R&D[1]"}})
	put(t, f, "logs/a.log", "x", 0)
	_, _, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg)
	wantAll(t, errs, `  "/R&D\\[1\\]/"`+"\n")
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
			wantAll(t, errs, `alvo "outro"`, "FALTA", "o pull confere o exclude de todos os alvos")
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
		return checkLeaks(ctx, &config.Config{Dir: dir, Source: dir}, []*pull.Source{src}, []pushRules{{source: dir, targets: []pull.PushExclude{{Target: "x", M: m}}}}, false)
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
	code, _, errs = pullYes(t, env, f, "logs/atalho") // pedido pelo nome, não veio: não é sucesso
	if code != 1 || !strings.Contains(errs, "falha (source) logs: logs/atalho é um link ou arquivo especial") {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
}

// Até listLimit avisos por origem, contando a releitura depois do before; o resto é uma linha.
func TestPullSkippedLinksLimit(t *testing.T) {
	f, fk, _ := pullFx(t, obj{
		"a": obj{"path": "a", "to": "in/a", "hooks": remoteHooks("rb", "")},
		"b": obj{"path": "b", "to": "in/b"},
	})
	put(t, f, "a/x", "x", 0)
	put(t, f, "b/x", "x", 0)
	first := 0
	srv := &oddServer{fakeRunner: fk, list: func(root string, in []transport.Info) ([]transport.Info, error) {
		if strings.HasSuffix(root, "/b") {
			return append(in, transport.Info{Path: "l", Symlink: true}), nil
		}
		for i := range listLimit + 5 {
			in = append(in, transport.Info{Path: fmt.Sprintf("l%03d", first+i), Symlink: true})
		}
		return in, nil
	}}
	const each, rest = "link ou arquivo especial pulado: a/l", "links ou arquivos especiais pulados em a: mais "
	_, _, errs := runHk(t, srv.env(), "pull", "local", "--dry-run", "-c", f.cfg)
	if strings.Count(errs, each) != listLimit {
		t.Errorf("limite:\n%s", errs)
	}
	wantAll(t, errs, "aviso: "+rest+"5 (use -v para listar tudo)\n", "pulado: b/l\n")
	if _, _, errs = runHk(t, srv.env(), "pull", "local", "--dry-run", "-v", "-c", f.cfg); strings.Count(errs, each) != listLimit+5 || strings.Contains(errs, rest) {
		t.Errorf("-v:\n%s", errs)
	}
	_, out, _ := pullYes(t, srv.env(), f, "--json")
	if strings.Count(out, each) != listLimit || strings.Count(out, rest) != 1 {
		t.Errorf("releitura igual:\n%s", out)
	}
	fk.on = map[string]func(){"; rb": func() { first = 100 }} // o before troca todos
	_, out, _ = pullYes(t, srv.env(), f, "--json")
	if strings.Count(out, each) != listLimit || !strings.Contains(out, rest+"25 (") {
		t.Errorf("releitura com outros links:\n%s", out)
	}
}

// gitInit faz do projeto um repositório, ou pula o teste sem git.
func gitInit(t *testing.T, f fx) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sem git")
	}
	if o, err := exec.Command("git", "-C", f.src, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(string(o))
	}
}

// O dump que o before cria só existe depois do plano: é a releitura que o confere.
func TestPullGitWarningAfterBefore(t *testing.T) {
	const dirLine = "origem dump: o git não ignora o que vem do servidor; acrescente ao .gitignore: /in/dump/"
	for name, c := range map[string]struct {
		file, ignore string
		there        bool // a origem já existe, e o plano avisa
		want         string
	}{
		"pasta":                {"dump/x.sql", "", false, dirLine},
		"arquivo":              {"dump", "", false, "ao .gitignore: /in/dump"},
		"já existia":           {"dump/x.sql", "", true, dirLine},
		"era pasta, é arquivo": {"dump", "", true, dirLine}, // a linha mudaria, e o aviso é um só
		"ignorada pelo nome":   {"dump/x.sql", "*.sql", false, ""},
		"ignorada como pasta":  {"dump/x.sql", "/in/dump/", false, ""},
		"ignorada só se pasta": {"dump", "/in/dump/", false, "ao .gitignore: /in/dump"},
	} {
		f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": remoteHooks("rb", "ra")}})
		gitInit(t, f)
		write(t, filepath.Join(f.src, ".gitignore"), c.ignore)
		if c.there {
			put(t, f, "dump/velho", "x", 0)
		}
		fk.on = map[string]func(){"; rb": func() {
			if c.file == "dump" {
				if err := os.RemoveAll(filepath.Join(f.dst, "dump")); err != nil {
					t.Error(err)
				}
			}
			put(t, f, c.file, "dados", 0)
		}}
		_, _, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg)
		if strings.Contains(errs, "gitignore") != c.there {
			t.Errorf("%s: no plano:\n%s", name, errs)
		}
		code, _, errs := pullYes(t, env, f, "-v")
		n := 0
		if c.want != "" {
			n = 1
			if at := strings.Index(errs, c.want+"\n"); at < 0 || at > strings.Index(errs, "download dump/") {
				t.Errorf("%s: o aviso sai antes de baixar:\n%s", name, errs)
			}
		}
		if code != 0 || len(fk.cmds) != 2 || strings.Count(errs, "gitignore") != n {
			t.Errorf("%s: código %d, comandos %q, stderr: %s", name, code, fk.cmds, errs)
		}
		for _, dir := range []string{f.dst, filepath.Join(f.src, "in")} {
			if err := os.RemoveAll(filepath.Join(dir, "dump")); err != nil {
				t.Fatal(err)
			}
		}
		if c.there {
			put(t, f, "dump/velho", "x", 0)
		}
		_, out, _ := pullYes(t, env, f, "--json")
		if w := fmt.Sprint(jsonOf(t, out)["warnings"]); strings.Count(w, "gitignore") != n || !strings.Contains(w, c.want) {
			t.Errorf("%s: warnings: %s", name, w)
		}
	}
}

func TestPullGitUnansweredAfterBefore(t *testing.T) {
	f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": remoteHooks("rb", "ra")}})
	gitInit(t, f)
	write(t, filepath.Join(f.src, ".git", "config"), "[")
	fk.on = map[string]func(){"; rb": func() { put(t, f, "dump/x.sql", "dados", 0) }}
	code, _, errs := pullYes(t, env, f)
	if code != 0 || len(fk.cmds) != 2 || here(f, "in/dump/x.sql") != "dados" || strings.Count(errs, "aviso: não deu para conferir o .gitignore: ") != 1 {
		t.Fatalf("código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
}

// Um Ctrl-C durante a conferência não pode sair como aviso, e o pull não segue.
func TestPullGitCheckCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var warns []string
	p := &puller{cfg: &config.Config{Dir: t.TempDir()}, gitWarned: map[string]bool{}, warn: func(m ...string) { warns = append(warns, m...) }}
	s := &pull.Source{Cfg: &config.PullSource{Name: "dump", To: "in"}, State: pull.StateOK, Items: []pull.Item{{Action: pull.Download}}}
	if err := p.gitCheck(ctx, s); !errors.Is(err, context.Canceled) || len(warns) != 0 {
		t.Fatalf("%v, avisos %q", err, warns)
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

// pullYes roda "pull local <args> --yes".
func pullYes(t *testing.T, env Env, f fx, args ...string) (int, string, string) {
	t.Helper()
	return runHk(t, env, append(append([]string{"pull", "local"}, args...), "--yes", "-c", f.cfg)...)
}

func pullResult(t *testing.T, out string) obj {
	t.Helper()
	res, ok := jsonOf(t, out)["result"].(obj)
	if !ok {
		t.Fatalf("sem result: %s", out)
	}
	return res
}

// here é o conteúdo de rel no projeto, ou "<ausente>".
func here(f fx, rel string) string {
	b, err := os.ReadFile(filepath.Join(f.src, filepath.FromSlash(rel)))
	if err != nil {
		return "<ausente>"
	}
	return string(b)
}

// wantFailed confere result.failed, item por item, como "path op".
func wantFailed(t *testing.T, res obj, want ...string) {
	t.Helper()
	got := []string{}
	for _, f := range res["failed"].([]any) {
		got = append(got, f.(obj)["path"].(string)+" "+f.(obj)["op"].(string))
	}
	if !slices.Equal(got, want) {
		t.Errorf("failed: %q, quero %q\n%v", got, want, res["failed"])
	}
}

func wantNoTemp(t *testing.T, f fx) {
	t.Helper()
	for _, p := range tree(t, f.src) {
		if transport.IsTemp(filepath.ToSlash(p)) {
			t.Errorf("sobrou %s", p)
		}
	}
}

// pendingAfter é o aviso de um after que não rodou.
func pendingAfter(name, label, cmd string) string {
	return fmt.Sprintf("origem %s: não rodou [%s] depois: %s; pode ter sobrado arquivo no servidor", name, label, cmd)
}

func remoteHooks(before, after string) obj {
	h := obj{}
	if before != "" {
		h["before"] = []string{before}
	}
	if after != "" {
		h["after"] = []string{after}
	}
	return obj{"remote": h}
}

func oneAtATime(_, tg map[string]any) { tg["concurrency"] = 1 }

func TestPullDownloads(t *testing.T) {
	f, fk, _ := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}})
	put(t, f, "logs/a.log", "linha", 0)
	put(t, f, "logs/d/b.log", "outra!", 0)
	srv := &oddServer{fakeRunner: fk}
	step := func(out string, fetched ...string) {
		t.Helper()
		srv.fetched = nil
		code, o, errs := pullYes(t, srv.env(), f)
		slices.Sort(srv.fetched)
		if code != 0 || !strings.HasSuffix(o, out+"\n") || !slices.Equal(srv.fetched, fetched) {
			t.Fatalf("código %d, baixou %q\n%s\n%s", code, srv.fetched, o, errs)
		}
	}
	step("Concluído: 2 baixados (11 B), 0 em dia, 0 falhas", "logs/a.log", "logs/d/b.log")
	if here(f, "in/logs/a.log") != "linha" || here(f, "in/logs/d/b.log") != "outra!" {
		t.Fatal("conteúdo")
	}
	wantNoTemp(t, f)
	step("Concluído: 0 baixados (0 B), 2 em dia, 0 falhas")
	put(t, f, "logs/a.log", "linha e mais", 1)
	step("Concluído: 1 baixado (12 B), 1 em dia, 0 falhas", "logs/a.log")
	if here(f, "in/logs/a.log") != "linha e mais" {
		t.Fatal("não trouxe o que cresceu")
	}
	if err := os.Remove(filepath.Join(f.src, "in/logs/d/b.log")); err != nil {
		t.Fatal(err)
	}
	step("Concluído: 1 baixado (6 B), 1 em dia, 0 falhas", "logs/d/b.log")
	put(t, f, "logs/a.log", "x", 2)
	if _, _, errs := pullYes(t, srv.env(), f, "-v"); !strings.Contains(errs, "download logs/a.log\n") {
		t.Fatalf("-v: %s", errs)
	}
}

func TestPullJSONResult(t *testing.T) {
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}})
	put(t, f, "logs/a.log", "linha", 0)
	code, out, errs := pullYes(t, env, f, "--json")
	if code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	res := pullResult(t, out)
	d := res["downloaded"].([]any)
	if want := (obj{"source": "logs", "path": "a.log", "local": "in/logs/a.log", "bytes": float64(5)}); len(d) != 1 || !maps.Equal(d[0].(obj), want) {
		t.Fatalf("downloaded: %v", d)
	}
	for _, k := range []string{"verified", "failed", "hooks"} {
		if l, ok := res[k].([]any); !ok || len(l) != 0 {
			t.Errorf("%s: %v", k, res[k])
		}
	}
}

func TestPullAsks(t *testing.T) {
	f, fk, env := pullFx(t, obj{
		"dump": obj{"path": "dump", "to": "in/dump", "hooks": obj{
			"local": obj{"before": []string{"echo lb>marca.txt"}}, "remote": obj{"before": []string{"rb"}}}},
		"some": obj{"path": "some", "to": "in/some"},
	})
	put(t, f, "dump/x", "x", 0)
	check := wantUntouched(t, f)
	args := []string{"pull", "local", "-c", f.cfg}
	stopped := func(code int, errs, want string) {
		t.Helper()
		if code != 1 || !strings.Contains(errs, "erro: "+want+"\n") || len(fk.cmds) != 0 {
			t.Fatalf("código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
		}
		check()
	}
	code, out, errs := runIn(t, true, "n\n", env, args...)
	stopped(code, errs, "cancelado")
	wantAll(t, out, "Baixar? [s/N] ")
	wantAll(t, errs, "falha (source) some: não existe no servidor\n") // quem responde precisa saber que ela não vem
	code, _, errs = runHk(t, env, args...)
	stopped(code, errs, "pull precisa de --yes quando não há terminal")
	code, out, errs = runHk(t, env, append(args, "--json")...)
	stopped(code, errs, "pull --json precisa de --yes")
	if m := jsonOf(t, out); m["plan"] == nil || m["result"] != nil {
		t.Fatalf("json: %s", out)
	}
	code, _, errs = runIn(t, true, "s\n", env, append(args, "dump")...)
	if code != 0 || here(f, "in/dump/x") != "x" || len(fk.cmds) != 1 || here(f, "marca.txt") == "<ausente>" {
		t.Fatalf("código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
}

func TestPullLockLetsOthersRun(t *testing.T) {
	f, fk, env := pullFx(t, obj{
		"dump": obj{"path": "dump", "to": "in/dump", "hooks": remoteHooks("rb", "ra")},
		"logs": obj{"path": "logs", "to": "in/logs"},
	})
	put(t, f, "dump/x", "x", 0)
	put(t, f, "logs/a", "a", 0)
	lockFile(t, f, 0)
	code, _, errs := pullYes(t, env, f, "logs")
	if code != 0 || !strings.Contains(errs, "aviso: alvo em uso") || here(f, "in/logs/a") != "a" {
		t.Fatalf("ocupada: código %d, stderr: %s", code, errs)
	}
	lockFile(t, f, 31*time.Minute)
	// o push toma sozinho um lock abandonado: o plan não pode mandar forçar
	if _, _, errs = runEnv(env, "plan", "local", "-c", f.cfg); !strings.Contains(errs, "lock abandonado") || strings.Contains(errs, "--force-unlock") {
		t.Fatalf("plan com lock abandonado: %s", errs)
	}
	code, _, errs = pullYes(t, env, f, "dump")
	if code != 0 || !strings.Contains(errs, "aviso: lock abandonado") || len(fk.cmds) != 2 {
		t.Fatalf("abandonada: código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
}

func TestPullNothingToDoNeedsNoYes(t *testing.T) {
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}, "zvazia": obj{"path": "vazia", "to": "in/vazia"}})
	put(t, f, "logs/a.log", "x", 0)
	inSync(t, f, "logs", "a.log")
	if err := os.MkdirAll(filepath.Join(f.dst, "vazia"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, out, errs := runHk(t, env, "pull", "local", "-c", f.cfg)
	if code != 0 || !strings.Contains(out, "Concluído: 0 baixados") || !strings.Contains(errs, "aviso: origem zvazia vazia\n") {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
}

func TestPullConflictIsKept(t *testing.T) {
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}})
	put(t, f, "logs/a.log", "do servidor", 0)
	put(t, f, "logs/b.log", "b", 0)
	write(t, filepath.Join(f.src, "in/logs/a.log"), "meu")
	code, out, errs := pullYes(t, env, f, "--json")
	res := pullResult(t, out)
	wantFailed(t, res, "logs/a.log conflict")
	if code != 1 || here(f, "in/logs/a.log") != "meu" || here(f, "in/logs/b.log") != "b" {
		t.Fatalf("código %d\n%s", code, out)
	}
	wantAll(t, errs, "falha (conflict) logs/a.log: existe aqui, sem registro e com outro tamanho\n")
	// só o conflito: não há o que perguntar
	code, out, errs = runHk(t, env, "pull", "local", "-c", f.cfg)
	if code != 1 || strings.Contains(errs, "--yes") || !strings.HasSuffix(out, "Concluído: 0 baixados (0 B), 1 em dia, 1 falha\n") {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
	if code, _, errs = pullYes(t, env, f, "logs/a.log", "--force"); code != 0 || here(f, "in/logs/a.log") != "do servidor" {
		t.Fatalf("--force: código %d, stderr: %s", code, errs)
	}
}

func TestPullVerify(t *testing.T) {
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}})
	put(t, f, "logs/a.log", "1234", 0)
	p := filepath.Join(f.src, "in/logs/a.log")
	write(t, p, "1234")
	when := day.AddDate(-1, 0, 0)
	if err := os.Chtimes(p, when, when); err != nil {
		t.Fatal(err)
	}
	code, out, errs := pullYes(t, env, f, "--json")
	res := pullResult(t, out)
	if fi, err := os.Stat(p); code != 0 || err != nil || !fi.ModTime().Equal(when) || len(res["verified"].([]any)) != 1 || len(res["downloaded"].([]any)) != 0 {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
	put(t, f, "logs/b.log", "1234", 0)
	write(t, filepath.Join(f.src, "in/logs/b.log"), "abcd")
	code, out, _ = pullYes(t, env, f, "--json")
	wantFailed(t, pullResult(t, out), "logs/b.log conflict")
	if code != 1 || here(f, "in/logs/b.log") != "abcd" {
		t.Fatalf("código %d\n%s", code, out)
	}
	put(t, f, "logs/c.log", "1", 0)
	write(t, filepath.Join(f.src, "in/logs/c.log"), "1")
	if _, out, _ = pullYes(t, env, f); !strings.HasSuffix(out, "Concluído: 0 baixados (0 B), 1 em dia, 1 conferido, 1 falha\n") {
		t.Fatal(out)
	}
}

func TestPullHookOrder(t *testing.T) {
	f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": obj{
		"local":  obj{"before": []string{"echo lb>>ordem.txt"}, "after": []string{"echo la>>ordem.txt"}},
		"remote": obj{"before": []string{"rb"}, "after": []string{"ra"}},
	}}})
	mark := func(what string) {
		w, err := os.OpenFile(filepath.Join(f.src, "ordem.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Error(err)
			return
		}
		defer w.Close()
		fmt.Fprintln(w, what)
	}
	fk.on = map[string]func(){
		"; rb": func() { mark("rb"); put(t, f, "dump/x.sql", "dados", 0) },
		"; ra": func() {
			mark("ra")
			if here(f, "in/dump/x.sql") != "dados" {
				t.Error("o arquivo ainda não estava aqui quando ra rodou")
			}
		},
	}
	code, out, errs := pullYes(t, env, f, "--json")
	if code != 0 {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
	if got := lines(here(f, "ordem.txt")); !slices.Equal(got, []string{"lb", "rb", "ra", "la"}) {
		t.Fatalf("ordem: %q", got)
	}
	if cd := "cd '" + f.dst + "' || exit 1; "; !slices.Equal(fk.cmds, []string{cd + "rb", cd + "ra"}) {
		t.Fatalf("comandos: %q", fk.cmds)
	}
	hs := pullResult(t, out)["hooks"].([]any)
	for _, h := range hs {
		if h.(obj)["source"] != "dump" || h.(obj)["exit_code"] != float64(0) {
			t.Errorf("hook: %v", h)
		}
	}
	if srcs, _, _ := pullPlan(t, out); len(hs) != 4 || srcs[0]["state"] != "created_by_hook" {
		t.Fatalf("json: %s", out)
	}
}

func TestPullHooksRunWithNothingToDownload(t *testing.T) {
	f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": remoteHooks("", "ra")}})
	if err := os.MkdirAll(filepath.Join(f.dst, "dump"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := runHk(t, env, "pull", "local", "-c", f.cfg); code != 1 || !strings.Contains(errs, "precisa de --yes") {
		t.Fatalf("há um hook a rodar: código %d, stderr: %s", code, errs)
	}
	if code, _, errs := pullYes(t, env, f); code != 0 || len(fk.cmds) != 1 {
		t.Fatalf("código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
	linkDir(t, f.src, filepath.Join(f.dst, "dump", "atalho")) // com um link pulado o after não roda: não há o que perguntar
	code, _, errs := runHk(t, env, "pull", "local", "-c", f.cfg)
	if code != 1 || strings.Contains(errs, "--yes") || !strings.Contains(errs, pendingAfter("dump", "remoto", "ra")) || len(fk.cmds) != 1 {
		t.Fatalf("link pulado: código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
}

func TestPullBeforeFailure(t *testing.T) {
	f, fk, env := pullFx(t, obj{
		"dump": obj{"path": "dump", "to": "in/dump", "hooks": remoteHooks("rb", "ra")},
		"logs": obj{"path": "logs", "to": "in/logs"},
	})
	put(t, f, "dump/x", "x", 0)
	put(t, f, "logs/a", "a", 0)
	fk.codes["; rb"] = 3
	code, _, errs := pullYes(t, env, f)
	if code != 1 || len(fk.cmds) != 1 || here(f, "in/dump/x") != "<ausente>" || here(f, "in/logs/a") != "a" {
		t.Fatalf("código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
	wantAll(t, errs, "falha (source) dump: hook remote before falhou (saída 3): rb\n",
		"aviso: origem dump: hooks.remote.before falhou; pode ter sobrado arquivo no servidor\n", pendingAfter("dump", "remoto", "ra"))
}

func TestPullSourceMissingAfterBefore(t *testing.T) {
	f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": remoteHooks("rb", "ra")}})
	code, out, errs := pullYes(t, env, f, "--json")
	res := pullResult(t, out)
	wantFailed(t, res, "dump source")
	if code != 1 || len(fk.cmds) != 1 || res["failed"].([]any)[0].(obj)["error"] != "não existe no servidor" {
		t.Fatalf("código %d, comandos %q\n%s\n%s", code, fk.cmds, out, errs)
	}
	wantAll(t, out, pendingAfter("dump", "remoto", "ra"))
}

func TestPullAfterNeedsEverything(t *testing.T) {
	for name, c := range map[string]struct {
		prep   func(f fx, srv *oddServer)
		failed []string
	}{
		"arquivo que falha": {func(_ fx, srv *oddServer) {
			srv.fetch = func(_ context.Context, p string) error {
				if p == "dump/x" {
					return os.ErrPermission
				}
				return nil
			}
		}, []string{"dump/x download"}},
		"conflito":    {func(f fx, _ *oddServer) { write(t, filepath.Join(f.src, "in/dump/x"), "meu") }, []string{"dump/x conflict"}},
		"recusado":    {func(f fx, _ *oddServer) { put(t, f, "dump/HEAD", "ref", 0) }, []string{"dump/HEAD refused"}},
		"link pulado": {func(f fx, _ *oddServer) { linkDir(t, f.src, filepath.Join(f.dst, "dump", "atalho")) }, nil},
		"cresceu": {func(f fx, srv *oddServer) {
			srv.fetch = func(_ context.Context, p string) error {
				if p == "dump/x" {
					put(t, f, "dump/x", "conteudo maior", 1)
				}
				return nil
			}
		}, []string{"dump/x download"}},
	} {
		f, fk, _ := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": obj{
			"local": obj{"after": []string{"echo la>la.txt"}}, "remote": obj{"after": []string{"ra"}}}}})
		put(t, f, "dump/x", "x", 0)
		put(t, f, "dump/y", "y", 0)
		srv := &oddServer{fakeRunner: fk}
		c.prep(f, srv)
		code, out, errs := pullYes(t, srv.env(), f, "--json")
		if code != 1 || len(fk.cmds) != 0 || here(f, "la.txt") != "<ausente>" || here(f, "in/dump/y") != "y" {
			t.Errorf("%s: código %d, comandos %q\n%s\n%s", name, code, fk.cmds, out, errs)
		}
		wantFailed(t, pullResult(t, out), c.failed...)
		warns := fmt.Sprint(jsonOf(t, out)["warnings"])
		wantAll(t, warns, pendingAfter("dump", "remoto", "ra"), pendingAfter("dump", "local", "echo la>la.txt"))
	}
}

func TestPullRemoteAfterFailureSkipsLocalAfter(t *testing.T) {
	f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": obj{
		"local": obj{"after": []string{"echo la>la.txt"}}, "remote": obj{"after": []string{"ra", "r2"}}}}})
	put(t, f, "dump/x", "x", 0)
	fk.codes["; ra"] = 1
	code, _, errs := pullYes(t, env, f)
	if code != 1 || len(fk.cmds) != 1 || here(f, "la.txt") != "<ausente>" || strings.Contains(errs, "depois: ra") {
		t.Fatalf("código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
	wantAll(t, errs, "falha (source) dump: hook remote after falhou (saída 1): ra\n",
		pendingAfter("dump", "remoto", "r2"), pendingAfter("dump", "local", "echo la>la.txt"))
}

func TestPullConflictSkipsHooks(t *testing.T) {
	f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": remoteHooks("rb", "ra")}})
	put(t, f, "dump/x", "do servidor", 0)
	write(t, filepath.Join(f.src, "in/dump/x"), "meu")
	code, _, errs := runHk(t, env, "pull", "local", "-c", f.cfg) // nada vai rodar: não pede --yes
	if code != 1 || len(fk.cmds) != 0 || strings.Contains(errs, "não rodou") {
		t.Fatalf("código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
	wantAll(t, errs, "falha (conflict) dump/x: ", "aviso: origem dump pulada: resolva os conflitos antes; nenhum comando rodou\n")
	if code, _, errs = pullYes(t, env, f, "dump", "--force"); code != 0 || len(fk.cmds) != 2 || here(f, "in/dump/x") != "do servidor" {
		t.Fatalf("--force: código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
}

func TestPullNewConflictAfterBefore(t *testing.T) {
	f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": remoteHooks("rb", "")}})
	put(t, f, "dump/x", "x", 0)
	write(t, filepath.Join(f.src, "in/dump/novo"), "meu")
	fk.on = map[string]func(){"; rb": func() { put(t, f, "dump/novo", "do servidor", 0) }}
	code, out, errs := pullYes(t, env, f, "dump", "--force", "--json")
	wantFailed(t, pullResult(t, out), "dump/novo conflict")
	if code != 1 || here(f, "in/dump/novo") != "meu" || here(f, "in/dump/x") != "x" || strings.Contains(out+errs, "--force") {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
}

func TestPullLeakAfterBefore(t *testing.T) {
	for _, c := range []struct {
		name    string
		exclude []string
		prep    func(f fx)
		before  func(f fx)
		line    string
	}{
		{"pasta nova", []string{"/in/*", "!/in/sub/"}, func(f fx) {
			put(t, f, "dump/a.log", "a", 0)
			if err := os.MkdirAll(filepath.Join(f.src, "in"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, func(f fx) { put(t, f, "dump/sub/b.log", "b", 0) }, "/in/sub/"},
		// antes do before, "in/" basta para uma pasta que ainda não existe; ele cria um arquivo
		{"arquivo", []string{"in/"}, func(fx) {}, func(f fx) { put(t, f, "dump", "b", 0) }, "/in"},
	} {
		for _, js := range []bool{true, false} {
			f, fk, env := pullFxWith(t, obj{"dump": obj{"path": "dump", "to": "in", "hooks": remoteHooks("rb", "ra")}},
				func(cfg, _ map[string]any) { cfg["exclude"] = c.exclude })
			c.prep(f)
			check := wantUntouched(t, f)
			fk.on = map[string]func(){"; rb": func() { c.before(f) }}
			args := []string{}
			if js {
				args = append(args, "--json")
			}
			code, out, errs := pullYes(t, env, f, args...)
			if code != 1 || len(fk.cmds) != 1 {
				t.Fatalf("%s: código %d, comandos %q\n%s\n%s", c.name, code, fk.cmds, out, errs)
			}
			wantAll(t, errs, "falha (source) dump: o próximo push para \"local\" enviaria o que veio do servidor; acrescente ao exclude do deployer.json:\n  \""+c.line+"\"\n")
			if js {
				wantFailed(t, pullResult(t, out), "dump source")
				wantAll(t, out, pendingAfter("dump", "remoto", "ra"))
			} else {
				wantAll(t, errs, pendingAfter("dump", "remoto", "ra"))
			}
			check()
		}
	}
}

// O os.Root recusa o link que o before pôs no destino; o texto dele não diz o que fazer.
func TestPullDestLinkedByBefore(t *testing.T) {
	f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": remoteHooks("rb", "")}})
	put(t, f, "dump/x", "x", 0)
	if err := os.MkdirAll(filepath.Join(f.src, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	fk.on = map[string]func(){"; rb": func() { linkDir(t, filepath.Join(f.src, "real"), filepath.Join(f.src, "in")) }}
	code, _, errs := pullYes(t, env, f)
	if code != 1 || !strings.Contains(errs, "falha (source) dump: o destino in/dump passa por um link") || strings.Contains(errs, "escapes") {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
}

// O link que o before pôs no destino pode levar para dentro do .git sem sair do projeto.
func TestPullDestMovedByBefore(t *testing.T) {
	f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": remoteHooks("rb", "")}})
	put(t, f, "dump/x", "x", 0)
	if err := os.MkdirAll(filepath.Join(f.src, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(f.src, "in")
	if err := os.Symlink(".git", link); err != nil {
		t.Skip("sem permissão para criar symlink")
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	fk.on = map[string]func(){"; rb": func() {
		if err := os.Symlink(".git", link); err != nil {
			t.Error(err)
		}
	}}
	code, _, errs := pullYes(t, env, f)
	if code != 1 || !strings.Contains(errs, `falha (source) dump: `) || !strings.Contains(errs, `destino "in/dump"`) || here(f, ".git/dump/x") != "<ausente>" {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
}

func TestPullGrew(t *testing.T) {
	f, fk, _ := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}})
	put(t, f, "logs/a.log", "linha", 0)
	srv := &oddServer{fakeRunner: fk, fetch: func(context.Context, string) error { put(t, f, "logs/a.log", "linha e mais", 1); return nil }}
	code, out, errs := pullYes(t, srv.env(), f, "--json")
	d := pullResult(t, out)["downloaded"].([]any)
	if code != 0 || here(f, "in/logs/a.log") != "linha" || d[0].(obj)["grew"] != true || d[0].(obj)["bytes"] != float64(5) {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
	wantAll(t, out, "logs/a.log cresceu durante a cópia: veio até o tamanho listado")
	srv.fetch = nil
	if code, _, errs := pullYes(t, srv.env(), f); code != 0 || here(f, "in/logs/a.log") != "linha e mais" {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
}

func TestPullStopsOnLostAndSink(t *testing.T) {
	for _, stop := range []error{transport.Lost(errors.New("cabo fora")), fmt.Errorf("%w: %w", transport.ErrSink, errors.New("disco cheio"))} {
		f, fk, _ := pullFxWith(t, obj{
			"a": obj{"path": "a", "to": "in/a", "hooks": remoteHooks("", "ra")},
			"b": obj{"path": "b", "to": "in/b"},
		}, oneAtATime)
		for _, p := range []string{"a/1", "a/2", "a/3", "b/1"} {
			put(t, f, p, p, 0)
		}
		srv := &oddServer{fakeRunner: fk, fetch: func(_ context.Context, p string) error {
			if p == "a/2" {
				return stop
			}
			return nil
		}}
		code, out, errs := pullYes(t, srv.env(), f, "-v")
		if code != 1 || len(fk.cmds) != 0 || !slices.Equal(srv.fetched, []string{"a/1", "a/2"}) {
			t.Fatalf("código %d, baixou %q, comandos %q\n%s\n%s", code, srv.fetched, fk.cmds, out, errs)
		}
		wantAll(t, errs, "falha (download) a/2: "+stop.Error()+"\n", "erro: "+stop.Error()+"\n", pendingAfter("a", "remoto", "ra"))
		if strings.Count(errs, "a/2") != 1 { // o arquivo que causou a parada aparece uma vez só
			t.Errorf("a/2 repetido:\n%s", errs)
		}
		wantAll(t, out, "Interrompido: 1 baixado (3 B), 0 em dia, 1 falha\n")
		wantNoTemp(t, f)
		srv.fetched = nil
		if code, out, _ := pullYes(t, srv.env(), f, "--json"); code != 1 || jsonOf(t, out)["error"] != stop.Error() || !slices.Equal(srv.fetched, []string{"a/2"}) {
			t.Fatalf("o que chegou não está no registro: %q\n%s", srv.fetched, out)
		} else {
			wantFailed(t, pullResult(t, out), "a/2 download")
		}
	}
}

func TestPullCancel(t *testing.T) {
	for _, where := range []string{"before", "Fetch", "after"} {
		f, fk, _ := pullFxWith(t, obj{
			"a": obj{"path": "a", "to": "in/a", "hooks": remoteHooks("rb", "ra")},
			"b": obj{"path": "b", "to": "in/b"},
		}, oneAtATime)
		for _, p := range []string{"a/1", "a/2", "b/1"} {
			put(t, f, p, p, 0)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		srv := &oddServer{fakeRunner: fk}
		want, cmds := []string{"a/1", "a/2"}, 1
		switch where {
		case "before":
			want = nil
			fk.on = map[string]func(){"; rb": cancel}
		case "after": // interrompido no meio: não se sabe se limpou
			cmds = 2
			fk.on = map[string]func(){"; ra": cancel}
		default:
			srv.fetch = func(ctx context.Context, p string) error {
				if p == "a/2" {
					cancel()
				}
				return ctx.Err()
			}
		}
		code, rep, errs := pullCtx(ctx, srv.env(), opts{global: global{config: f.cfg}, cmd: "pull", target: "local", yes: true})
		if code != 1 || rep.Error != "cancelado" || len(fk.cmds) != cmds || !slices.Equal(srv.fetched, want) || len(rep.Result.(*jsonPullResult).Failed) != 0 {
			t.Fatalf("%s: código %d, baixou %q, comandos %q, stderr: %s", where, code, srv.fetched, fk.cmds, errs)
		}
		wantAll(t, errs, pendingAfter("a", "remoto", "ra"))
		wantNoTemp(t, f)
		if where == "Fetch" {
			srv.fetch, srv.fetched = nil, nil
			if code, _, errs := pullYes(t, srv.env(), f, "a"); code != 0 || !slices.Equal(srv.fetched, []string{"a/2"}) {
				t.Fatalf("registro: código %d, baixou %q, stderr: %s", code, srv.fetched, errs)
			}
		}
	}
}

func TestPullHookSecretScrubbed(t *testing.T) {
	t.Setenv("X", "segredo-do-hook")
	for _, fails := range []string{"", "; rb", "; ra"} {
		for _, js := range []bool{true, false} {
			f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": obj{
				"local":  obj{"before": []string{"echo lb ${X}"}, "after": []string{"echo la ${X}"}},
				"remote": obj{"before": []string{"rb ${X}"}, "after": []string{"ra ${X}"}},
			}}})
			put(t, f, "dump/x", "x", 0)
			fk.echo = true
			code := 0
			if fails != "" {
				fk.codes[fails], code = 1, 1
			}
			args := []string{}
			if js {
				args = append(args, "--json")
			}
			got, out, errs := pullYes(t, env, f, args...)
			if got != code || strings.Contains(out+errs, "segredo-do-hook") || !strings.Contains(out+errs, "recebi: ") {
				t.Errorf("falha %q, json %v: código %d\n%s\n%s", fails, js, got, out, errs)
			}
		}
	}
}

func TestPullNamesNeverReachCommands(t *testing.T) {
	name := "$(touch x) y.log"
	if runtime.GOOS != "windows" {
		name = "$(touch x); touch y.log"
	}
	f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": remoteHooks("rb", "ra")}})
	put(t, f, "dump/"+name, "x", 0)
	code, _, errs := pullYes(t, env, f)
	if cd := "cd '" + f.dst + "' || exit 1; "; code != 0 || here(f, "in/dump/"+name) != "x" || !slices.Equal(fk.cmds, []string{cd + "rb", cd + "ra"}) {
		t.Fatalf("código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
}

func TestPullPrivateModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sem modo de arquivo no Windows")
	}
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}})
	put(t, f, "logs/d/a.log", "x", 0)
	for _, p := range []string{"logs", "logs/d", "logs/d/a.log"} {
		if err := os.Chmod(filepath.Join(f.dst, p), 0o777); err != nil {
			t.Fatal(err)
		}
	}
	if code, _, errs := pullYes(t, env, f); code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	for p, want := range map[string]fs.FileMode{"in": 0o700, "in/logs": 0o700, "in/logs/d": 0o700, "in/logs/d/a.log": 0o600} {
		if fi, err := os.Stat(filepath.Join(f.src, p)); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v, %v", p, fi.Mode(), err)
		}
	}
}

func TestPullLeavesPushStateAlone(t *testing.T) {
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}})
	put(t, f, "logs/a.log", "x", 0)
	if code, _, errs := pullYes(t, env, f); code != 0 {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	if _, err := os.Stat(f.stateDir); !os.IsNotExist(err) {
		t.Fatalf("mexeu no estado do push: %v", tree(t, f.stateDir))
	}
	if code, out, errs := runHk(t, env, "plan", "local", "-v", "-c", f.cfg); code != 0 || strings.Contains(out, "in/") || !strings.Contains(out, "a.txt") {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
}

func TestPullNeedsRunner(t *testing.T) {
	f, _, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": obj{
		"local": obj{"before": []string{"echo lb>marca.txt"}}, "remote": obj{"after": []string{"ra"}}}}})
	put(t, f, "dump/x", "x", 0)
	check := wantUntouched(t, f)
	env.Connect = func(context.Context, *config.Target, bool) (transport.Transport, error) { return local.New(1), nil }
	if code, _, errs := pullYes(t, env, f); code != 2 || !strings.Contains(errs, "hooks.remote exige um alvo que execute comandos") {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	check()
}

// O próximo pull compara o que já veio: perder o registro não pode segurar o after.
func TestPullRegistryFailureIsWarning(t *testing.T) {
	f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": remoteHooks("", "ra")}})
	put(t, f, "dump/x", "x", 0)
	dir, err := paths.StateDir()
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "pull"), "um arquivo no lugar da pasta")
	code, _, errs := pullYes(t, env, f)
	if code != 0 || len(fk.cmds) != 1 || !strings.Contains(errs, "aviso: origem dump: registro não gravado: ") {
		t.Fatalf("código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
}

// Também o que está em dia, e o conflito, precisa estar fora do push; o recusado não vem.
func TestPullLeakByAction(t *testing.T) {
	for name, c := range map[string]struct {
		file string
		prep func(f fx)
		code int
	}{
		"em dia":   {"a.log", func(f fx) { inSync(t, f, "logs", "a.log") }, 2},
		"conflito": {"a.log", func(f fx) { write(t, filepath.Join(f.src, "in/a.log"), "meu") }, 2},
		"recusado": {"HEAD", func(fx) {}, 0},
	} {
		f, _, env := pullFxWith(t, obj{"logs": obj{"path": "logs", "to": "in"}}, func(cfg, _ map[string]any) { cfg["exclude"] = []string{} })
		put(t, f, "logs/"+c.file, "x", 0)
		c.prep(f)
		if code, _, errs := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg); code != c.code {
			t.Errorf("%s: código %d, stderr: %s", name, code, errs)
		}
	}
}

func TestPullLockByHook(t *testing.T) {
	f, _, env := pullFx(t, obj{
		"l": obj{"path": "l", "to": "in/l", "hooks": obj{"local": obj{"before": []string{"echo x"}}}},
		"r": obj{"path": "r", "to": "in/r", "hooks": remoteHooks("rb", "")},
	})
	put(t, f, "l/x", "x", 0)
	lockFile(t, f, 0)
	if code, _, errs := pullYes(t, env, f, "r"); code != 3 {
		t.Errorf("remote.before: código %d, stderr: %s", code, errs)
	}
	if code, _, errs := pullYes(t, env, f, "l"); code != 0 {
		t.Errorf("só local: código %d, stderr: %s", code, errs)
	}
}

func TestPullSourceErrorScrubbed(t *testing.T) {
	t.Setenv("X", "segredo")
	f, fk, _ := pullFx(t, obj{"a": obj{"path": "a", "to": "in/a", "hooks": obj{"local": obj{"after": []string{"echo ${X}"}}}}})
	fk.warns = []string{"aviso com segredo"}
	srv := &oddServer{fakeRunner: fk, follow: func(string) error { return errors.New("falhou segredo\n\x1b[2J") }}
	for _, last := range []string{"--dry-run", "--yes"} {
		_, out, errs := runHk(t, srv.env(), "pull", "local", "--json", "-c", f.cfg, last)
		if strings.Contains(out+errs, "segredo") || strings.Contains(errs, "\x1b") || !strings.Contains(out, "aviso com ***") {
			t.Errorf("%s:\n%s\n%s", last, out, errs)
		}
		if last == "--yes" {
			wantFailed(t, pullResult(t, out), "a source")
		}
	}
}

func TestPullRefusedAndLinksInPlan(t *testing.T) {
	f, fk, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in"}})
	put(t, f, "logs/.git/x", "x", 0)
	put(t, f, "logs/a", "x", 0)
	_, out, _ := runHk(t, env, "pull", "local", "--dry-run", "-c", f.cfg)
	wantAll(t, out, "(1 de 1)") // a pasta recusada não é um dos arquivos
	_, out, _ = runHk(t, env, "pull", "local", "--dry-run", "--json", "-c", f.cfg)
	if _, files, _ := pullPlan(t, out); files[0]["action"] != "refused" || files[0]["reason"] == nil {
		t.Errorf("files: %v", files)
	}
	if err := os.RemoveAll(filepath.Join(f.dst, "logs", ".git")); err != nil { // o recusado também conta como "não vazia"
		t.Fatal(err)
	}
	srv := &oddServer{fakeRunner: fk, list: func(string, []transport.Info) ([]transport.Info, error) {
		return []transport.Info{{Path: "l", Symlink: true}}, nil
	}}
	if _, _, errs := runHk(t, srv.env(), "pull", "local", "--dry-run", "-c", f.cfg); strings.Contains(errs, "vazia") || !strings.Contains(errs, "pulado: logs/l\n") {
		t.Errorf("só um link: %s", errs)
	}
}

func TestPullKeepsFileEditedMeanwhile(t *testing.T) {
	f, fk, _ := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}})
	put(t, f, "logs/a.log", "servidor", 0)
	srv := &oddServer{fakeRunner: fk, fetch: func(context.Context, string) error {
		write(t, filepath.Join(f.src, "in/logs/a.log"), "meu")
		return nil
	}}
	code, out, errs := pullYes(t, srv.env(), f, "--json")
	wantFailed(t, pullResult(t, out), "logs/a.log conflict")
	if code != 1 || here(f, "in/logs/a.log") != "meu" {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
}

// A origem a, ao baixar, vê surgir um link no destino da b: só o OpenDest da b o encontra.
func TestPullDestLinkedMidway(t *testing.T) {
	f, fk, _ := pullFx(t, obj{"a": obj{"path": "a", "to": "in/a"}, "b": obj{"path": "b", "to": "in/b", "hooks": remoteHooks("", "ra")}})
	put(t, f, "a/1", "1", 0)
	put(t, f, "b/1", "1", 0)
	out := t.TempDir()
	srv := &oddServer{fakeRunner: fk, fetch: func(_ context.Context, p string) error {
		if p == "a/1" {
			linkDir(t, out, filepath.Join(f.src, "in/b"))
		}
		return nil
	}}
	code, _, errs := pullYes(t, srv.env(), f)
	if code != 1 || strings.Contains(errs, "escapes") {
		t.Errorf("código %d, stderr: %s", code, errs)
	}
	wantAll(t, errs, "falha (source) b: o destino in/b passa por um link", pendingAfter("b", "remoto", "ra"))
}

func TestPullSubdirLinkedMidway(t *testing.T) {
	f, fk, _ := pullFxWith(t, obj{"a": obj{"path": "a", "to": "in/a"}}, oneAtATime)
	put(t, f, "a/1", "1", 0)
	put(t, f, "a/sub/2", "1", 0)
	out := t.TempDir()
	srv := &oddServer{fakeRunner: fk, fetch: func(_ context.Context, p string) error {
		if p == "a/1" {
			linkDir(t, out, filepath.Join(f.src, "in/a/sub"))
		}
		return nil
	}}
	code, _, errs := pullYes(t, srv.env(), f)
	if code != 1 || strings.Contains(errs, "escapes") || !strings.Contains(errs, "falha (download) a/sub/2: o destino in/a passa por um link") {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
}

func TestPullLostAfterBefore(t *testing.T) {
	f, fk, _ := pullFx(t, obj{"a": obj{"path": "a", "to": "in/a", "hooks": remoteHooks("rb", "ra")}, "b": obj{"path": "b", "to": "in/b"}})
	put(t, f, "a/1", "1", 0)
	put(t, f, "b/1", "1", 0)
	srv := &oddServer{fakeRunner: fk, follow: func(string) error {
		if len(fk.cmds) > 0 {
			return transport.Lost(errors.New("cabo fora"))
		}
		return nil
	}}
	code, out, errs := pullYes(t, srv.env(), f)
	if code != 1 || len(srv.fetched) != 0 {
		t.Fatalf("código %d, baixou %q\n%s\n%s", code, srv.fetched, out, errs)
	}
	wantAll(t, errs, "erro: ", "cabo fora", pendingAfter("a", "remoto", "ra"))
}

func TestPullRefusedSkipsHooks(t *testing.T) {
	f, fk, env := pullFx(t, obj{"dump": obj{"path": "dump", "to": "in/dump", "hooks": remoteHooks("rb", "ra")}})
	put(t, f, "dump/HEAD", "x", 0)
	put(t, f, "dump/y", "x", 0)
	code, _, errs := pullYes(t, env, f)
	if code != 1 || len(fk.cmds) != 0 || here(f, "in/dump/y") != "<ausente>" {
		t.Fatalf("código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
}

func TestPullGrewSkipsLocalAfter(t *testing.T) {
	f, fk, _ := pullFx(t, obj{"d": obj{"path": "d", "to": "in/d", "hooks": obj{"local": obj{"after": []string{"echo la>la.txt"}}}}})
	put(t, f, "d/x", "x", 0)
	srv := &oddServer{fakeRunner: fk, fetch: func(context.Context, string) error { put(t, f, "d/x", "xyz", 1); return nil }}
	if code, _, errs := pullYes(t, srv.env(), f); code != 1 || here(f, "la.txt") != "<ausente>" {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
}

// O after daqui pode mover o destino: o pull já não o segura aberto.
func TestPullLocalAfterMovesDest(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("só o Windows prende uma pasta aberta")
	}
	f, _, env := pullFx(t, obj{"d": obj{"path": "d", "to": "in/d", "hooks": obj{"local": obj{"after": []string{`move in fora`}}}}})
	put(t, f, "d/x", "x", 0)
	code, out, errs := pullYes(t, env, f)
	if code != 0 || here(f, "fora/d/x") != "x" {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
}

func TestPullFileErrorScrubbed(t *testing.T) {
	t.Setenv("X", "segredo")
	f, fk, _ := pullFx(t, obj{"a": obj{"path": "a", "to": "in/a", "hooks": obj{"local": obj{"after": []string{"echo ${X}"}}}}})
	put(t, f, "a/1", "x", 0)
	srv := &oddServer{fakeRunner: fk, fetch: func(context.Context, string) error { return errors.New("negado segredo") }}
	for _, args := range [][]string{{"--json"}, nil} {
		if _, out, errs := pullYes(t, srv.env(), f, args...); strings.Contains(out+errs, "segredo") || !strings.Contains(errs, "negado ***") {
			t.Fatalf("%q:\n%s\n%s", args, out, errs)
		}
	}
}

// O verify também trafega o arquivo inteiro.
func TestPullVerifyAsks(t *testing.T) {
	f, _, env := pullFx(t, obj{"a": obj{"path": "a", "to": "in/a"}})
	put(t, f, "a/1", "x", 0)
	write(t, filepath.Join(f.src, "in/a/1"), "x")
	if code, _, errs := runHk(t, env, "pull", "local", "-c", f.cfg); code != 1 || !strings.Contains(errs, "precisa de --yes") {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
}

// onAnswer responde "s" à pergunta, depois de rodar do.
type onAnswer struct {
	do   func()
	done bool
}

func (r *onAnswer) Read(b []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.do()
	r.done = true
	return copy(b, "s\n"), nil
}

// O after pode apagar a pasta inteira no servidor: o que nasceu ou mudou depois da listagem não veio.
func TestPullAfterNeedsUnchangedSource(t *testing.T) {
	const changed = "falha (source) logs: a origem mudou no servidor durante a cópia; rode de novo"
	for name, c := range map[string]struct {
		opts      obj // campos a mais da origem
		args      []string
		asking    func(f fx) // durante a pergunta
		copied    func(f fx) // com a.log já aqui, antes de b.log
		failsList bool       // a releitura falha
		bad       bool
	}{
		"nada mudou":                       {},
		"nada mudou, com latest":           {opts: obj{"latest": 1}},
		"nada mudou, com --all":            {opts: obj{"latest": 1}, args: []string{"--all"}},
		"nada mudou, com --force":          {args: []string{"logs", "--force"}},
		"nasce na pergunta":                {asking: func(f fx) { put(t, f, "logs/c.log", "novo", 0) }, bad: true},
		"nasce na cópia":                   {copied: func(f fx) { put(t, f, "logs/c.log", "novo", 0) }, bad: true},
		"nasce fora do latest":             {opts: obj{"latest": 1}, copied: func(f fx) { put(t, f, "logs/c.log", "novo", -5) }, bad: true},
		"nasce no exclude":                 {opts: obj{"exclude": []string{"*.tmp"}}, copied: func(f fx) { put(t, f, "logs/c.tmp", "novo", 0) }},
		"cresce depois de copiado":         {copied: func(f fx) { put(t, f, "logs/a.log", "a e mais", 0) }, bad: true},
		"só a data muda depois de copiado": {copied: func(f fx) { put(t, f, "logs/a.log", "a", 3) }, bad: true},
		"aparece um link":                  {copied: func(f fx) { linkDir(t, f.src, filepath.Join(f.dst, "logs", "l")) }, bad: true},
		"some depois de copiado": {copied: func(f fx) {
			if err := os.Remove(filepath.Join(f.dst, "logs", "a.log")); err != nil {
				t.Error(err)
			}
		}, bad: true},
		"a releitura falha": {failsList: true, bad: true},
	} {
		t.Run(name, func(t *testing.T) {
			logs := obj{"path": "logs", "to": "in/logs", "hooks": obj{
				"remote": obj{"after": []string{"ra", "r2"}}, "local": obj{"after": []string{"echo la>la.txt"}}}}
			maps.Copy(logs, c.opts)
			f, fk, _ := pullFxWith(t, obj{"logs": logs}, oneAtATime)
			put(t, f, "logs/a.log", "a", 0)
			put(t, f, "logs/b.log", "b", 1)
			// o primeiro after apaga a pasta: não se relê depois dele
			fk.on = map[string]func(){"; ra": func() {
				if err := os.RemoveAll(filepath.Join(f.dst, "logs")); err != nil {
					t.Error(err)
				}
			}}
			lists := 0
			srv := &oddServer{fakeRunner: fk,
				fetch: func(_ context.Context, p string) error {
					if p == "logs/b.log" && c.copied != nil {
						c.copied(f)
					}
					return nil
				},
				list: func(_ string, in []transport.Info) ([]transport.Info, error) {
					if lists++; lists > 1 && c.failsList {
						return nil, errors.New("negado")
					}
					return in, nil
				}}
			env := srv.env()
			env.IsTTY, env.Getenv, env.Now = func() bool { return true }, os.Getenv, time.Now
			var out, errb bytes.Buffer
			in := &onAnswer{do: func() {
				if c.asking != nil {
					c.asking(f)
				}
			}}
			code := MainEnv(append([]string{"pull", "local", "-c", f.cfg}, c.args...), in, &out, &errb, env)
			errs := errb.String()
			if here(f, "in/logs/b.log") != "b" {
				t.Errorf("b.log não veio:\n%s", errs)
			}
			if !c.bad {
				if code != 0 || len(fk.cmds) != 2 || strings.TrimSpace(here(f, "la.txt")) != "la" || lists != 2 {
					t.Fatalf("código %d, comandos %q, listagens %d\n%s", code, fk.cmds, lists, errs)
				}
				return
			}
			if code != 1 || len(fk.cmds) != 0 || here(f, "la.txt") != "<ausente>" {
				t.Fatalf("código %d, comandos %q\n%s\n%s", code, fk.cmds, out.String(), errs)
			}
			wantAll(t, errs, changed, pendingAfter("logs", "remoto", "ra"), pendingAfter("logs", "remoto", "r2"), pendingAfter("logs", "local", "echo la>la.txt"))
		})
	}
}

// Sem after não há o que proteger, e a releitura não repete os avisos da origem.
func TestPullRereadsOnlyForAfter(t *testing.T) {
	for _, after := range []string{"", "ra"} {
		f, fk, _ := pullFx(t, obj{"db": obj{"path": "db", "to": "in/db", "latest": 1, "hooks": remoteHooks("", after)}})
		put(t, f, "db/1", "1", 0)
		put(t, f, "db/2", "2", 1)
		n := 0
		srv := &oddServer{fakeRunner: fk, list: func(_ string, in []transport.Info) ([]transport.Info, error) { n++; return in, nil }}
		code, _, errs := pullYes(t, srv.env(), f)
		if want := 1 + len(fk.cmds); code != 0 || n != want || strings.Count(errs, "não será baixado") != len(fk.cmds) {
			t.Errorf("after %q: código %d, listagens %d\n%s", after, code, n, errs)
		}
	}
}

// O after só local também apaga a origem, e o renome no servidor não muda contagem, tamanho nem data.
func TestPullLocalAfterNeedsUnchangedSource(t *testing.T) {
	f, fk, _ := pullFxWith(t, obj{"logs": obj{"path": "logs", "to": "in/logs", "hooks": obj{"local": obj{"after": []string{"echo la>la.txt"}}}}}, oneAtATime)
	put(t, f, "logs/a.log", "a", 0)
	put(t, f, "logs/b.log", "b", 1)
	srv := &oddServer{fakeRunner: fk, fetch: func(_ context.Context, p string) error {
		if p != "logs/b.log" {
			return nil
		}
		return os.Rename(filepath.Join(f.dst, "logs", "a.log"), filepath.Join(f.dst, "logs", "a2.log"))
	}}
	code, _, errs := pullYes(t, srv.env(), f)
	if code != 1 || here(f, "in/logs/b.log") != "b" || here(f, "la.txt") != "<ausente>" {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	wantAll(t, errs, "a origem mudou no servidor durante a cópia", pendingAfter("logs", "local", "echo la>la.txt"))
}

// A pasta vazia que some só difere no estado: não há arquivo a comparar.
func TestPullAfterNeedsEmptySourceStillThere(t *testing.T) {
	f, fk, _ := pullFx(t, obj{"d": obj{"path": "d", "to": "in/d", "hooks": remoteHooks("rb", "ra")}})
	dir := filepath.Join(filepath.FromSlash(f.dst), "d")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	lists := 0
	srv := &oddServer{fakeRunner: fk, list: func(_ string, in []transport.Info) ([]transport.Info, error) {
		if lists++; lists == 2 { // a releitura depois do before; a de antes do after já não a acha
			return in, os.Remove(dir)
		}
		return in, nil
	}}
	code, _, errs := pullYes(t, srv.env(), f)
	if code != 1 || lists != 2 || len(fk.cmds) != 1 {
		t.Fatalf("código %d, listagens %d, comandos %q, stderr: %s", code, lists, fk.cmds, errs)
	}
	wantAll(t, errs, "a origem mudou no servidor durante a cópia", pendingAfter("d", "remoto", "ra"))
}

// Queda de rede ou Ctrl-C na releitura param o comando, como em qualquer listagem.
func TestPullRereadStops(t *testing.T) {
	f, fk, _ := pullFx(t, obj{"a": obj{"path": "a", "to": "in/a", "hooks": remoteHooks("", "ra")}, "b": obj{"path": "b", "to": "in/b"}})
	put(t, f, "a/1", "1", 0)
	put(t, f, "b/1", "1", 0)
	lists := 0
	srv := &oddServer{fakeRunner: fk, list: func(_ string, in []transport.Info) ([]transport.Info, error) {
		if lists++; lists > 2 {
			return nil, transport.Lost(errors.New("cabo fora"))
		}
		return in, nil
	}}
	code, _, errs := pullYes(t, srv.env(), f)
	if code != 1 || len(fk.cmds) != 0 || here(f, "in/a/1") != "1" || here(f, "in/b/1") != "<ausente>" {
		t.Fatalf("código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
	wantAll(t, errs, "erro: ", "cabo fora", pendingAfter("a", "remoto", "ra"))
}

// O after apaga no servidor e o nome se repete: o plano diz que a cópia daqui, talvez a única, será trocada.
func TestPullPlanShowsReplaced(t *testing.T) {
	f, _, env := pullFx(t, obj{"logs": obj{"path": "logs", "to": "in/logs"}})
	for name, body := range map[string]string{"app.log": "dia 1: tudo", "vazio.log": "", "meu.log": "abc"} {
		put(t, f, "logs/"+name, body, 0)
		inSync(t, f, "logs", name)
	}
	put(t, f, "logs/app.log", "dia 2", 1)
	put(t, f, "logs/vazio.log", "agora tem", 1)
	put(t, f, "logs/novo.log", "novo", 1)
	put(t, f, "logs/meu.log", "do servidor", 1)
	write(t, filepath.Join(f.src, "in/logs/meu.log"), "editado")
	args := []string{"pull", "local", "logs", "--dry-run", "-c", f.cfg}
	_, out, _ := runHk(t, env, args...)
	wantAll(t, out, "  + app.log  5 B  21/12/2026 10:30  substitui o daqui (11 B)\n",
		"  + vazio.log  9 B  21/12/2026 10:30  substitui o daqui (0 B)\n", "  + novo.log  4 B  21/12/2026 10:30\n")
	for _, force := range []bool{false, true} {
		args, want := append(args, "--json"), obj{"app.log": float64(11), "vazio.log": float64(0)}
		if force {
			args, want["meu.log"] = append(args, "--force"), float64(7)
		}
		_, out, _ = runHk(t, env, args...)
		_, files, _ := pullPlan(t, out)
		got := obj{}
		for _, i := range files {
			if n, has := i["replaces_bytes"]; has {
				got[i["path"].(string)] = n
			}
		}
		if len(files) != 4 || !maps.Equal(got, want) {
			t.Errorf("--force %v: %v, quero %v\n%s", force, got, want, out)
		}
	}
}

// Origem em erro não roda nada, e o after que ficou pendente é citado como nas outras falhas.
func TestPullSourceErrorNamesPendingAfter(t *testing.T) {
	f, fk, env := pullFx(t, obj{"miss": obj{"path": "miss", "to": "in/miss", "hooks": obj{"local": obj{"after": []string{"echo M"}}}}})
	code, out, errs := runHk(t, env, "pull", "local", "--yes", "--json", "-c", f.cfg)
	warns, _ := json.Marshal(jsonOf(t, out)["warnings"])
	if code != 1 || len(fk.cmds) != 0 {
		t.Fatalf("código %d, comandos %q, stderr: %s", code, fk.cmds, errs)
	}
	wantAll(t, string(warns), "origem miss: não rodou [local] depois: echo M; pode ter sobrado arquivo no servidor")
}
