package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/state"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// multi monta b, a e c, nesta ordem, em pastas irmãs da do config, no alvo sftp "s" (o fake). dials conta as conexões.
type multi struct {
	fx
	root  string
	fk    *fakeRunner
	env   Env
	dials int
}

func multiFx(t *testing.T, edit func(p map[string]obj, targets map[string]any)) *multi {
	t.Helper()
	x := &multi{}
	names := []string{"b", "a", "c"}
	body := ""
	x.fx = setup(t, func(cfg, tg map[string]any) {
		tg["type"], tg["host"], tg["user"] = "sftp", "h.example", "u"
		targets := map[string]any{"s": tg}
		ps := map[string]obj{}
		for _, n := range names {
			ps[n] = obj{"path": "../" + n, "to": n, "targets": []string{"s"}}
		}
		if edit != nil {
			edit(ps, targets)
		}
		var l []string // o json.Marshal de um map poria em ordem alfabética, e a ordem é o que se testa
		for _, n := range names {
			if ps[n] != nil {
				l = append(l, `"`+n+`":`+js(t, ps[n]))
			}
		}
		body = `{"projects":{` + strings.Join(l, ",") + `},"targets":` + js(t, targets) + `}`
	})
	x.root = filepath.Dir(x.src)
	for _, n := range names {
		write(t, filepath.Join(x.root, n, n+".txt"), n)
	}
	write(t, x.cfg, body)
	trustCfg(t, x.cfg)
	x.fk = newFake(x.fx)
	x.env = Env{Connect: func(context.Context, *config.Target, bool) (transport.Transport, error) { x.dials++; return x.fk, nil }}
	return x
}

func (x *multi) has(p string) bool {
	_, err := os.Stat(filepath.Join(filepath.FromSlash(x.dst), p))
	return err == nil
}

func (x *multi) locks() []string {
	l, _ := filepath.Glob(filepath.Join(filepath.FromSlash(x.stateDir), "*", "lock"))
	return l
}

func hk(where, phase string, cmds ...string) obj { return obj{where: obj{phase: cmds}} }

// projs lê o --json: "projeto>alvo status", na ordem.
func projs(t *testing.T, out string) (l []string, m []map[string]any) {
	t.Helper()
	j := jsonOf(t, out)
	if j["plan"] != nil || j["result"] != nil || j["target"] != "" {
		t.Errorf("raiz: %v %v %v", j["plan"], j["result"], j["target"])
	}
	for _, v := range j["projects"].([]any) {
		p := v.(map[string]any)
		l, m = append(l, p["project"].(string)+">"+p["target"].(string)+" "+p["status"].(string)), append(m, p)
	}
	return l, m
}

func TestPushProjectsInFileOrder(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, _ map[string]any) {
		for n := range p {
			p[n]["hooks"] = hk("remote", "after", "fim-"+n)
		}
	})
	code, out, errs := runHk(t, x.env, "push", "--yes", "--json", "-c", x.cfg)
	got, m := projs(t, out)
	if code != 0 || !slices.Equal(got, []string{"b>s done", "a>s done", "c>s done"}) {
		t.Fatalf("%d %v %s", code, got, errs)
	}
	if up := m[1]["result"].(map[string]any)["uploaded"].([]any); len(up) != 1 || up[0] != "a.txt" {
		t.Errorf("a enviou %v", up)
	}
	if len(x.fk.cmds) != 3 || !strings.Contains(x.fk.cmds[0], "/b' || exit 1; fim-b") || !strings.Contains(x.fk.cmds[2], "fim-c") {
		t.Errorf("%q", x.fk.cmds)
	}
	if x.dials != 1 || !x.has("a/a.txt") || !x.has("b/b.txt") || len(x.locks()) != 0 {
		t.Errorf("conexões %d, travas %v", x.dials, x.locks())
	}
	code, out, _ = runHk(t, x.env, "plan", "--json", "-c", x.cfg)
	if got, m = projs(t, out); code != 0 || !slices.Equal(got, []string{"b>s planned", "a>s planned", "c>s planned"}) || len(planList(t, m[0], "upload")) != 0 {
		t.Errorf("%d %v", code, got)
	}
}

func TestPushSelectsProjects(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, targets map[string]any) {
		o := obj{}
		for k, v := range targets["s"].(map[string]any) {
			o[k] = v
		}
		o["path"], o["host"] = o["path"].(string)+"2", "outro"
		targets["o"] = o
		p["a"]["targets"] = []string{"o", "s"}
	})
	for _, c := range []struct {
		args []string
		want []string
	}{
		{nil, []string{"b>s", "a>o", "a>s", "c>s"}},
		{[]string{"c", "a"}, []string{"a>o", "a>s", "c>s"}},
		{[]string{"--target", "o"}, []string{"a>o"}},
		{[]string{"a", "--target", "s"}, []string{"a>s"}},
	} {
		x.dials = 0
		code, out, errs := runHk(t, x.env, append(append([]string{"plan"}, c.args...), "--json", "-c", x.cfg)...)
		got, _ := projs(t, out)
		for i := range got {
			got[i] = strings.TrimSuffix(got[i], " planned")
		}
		if code != 0 || !slices.Equal(got, c.want) {
			t.Errorf("%v: %d %v %s", c.args, code, got, errs)
		}
		if c.args == nil && x.dials != 2 {
			t.Errorf("%d conexões para dois servidores", x.dials)
		}
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"nada"}, `projeto "nada" não existe`},
		{[]string{"s"}, "--target s"},
		{[]string{"--target", "nada"}, `"nada"`},
		{[]string{"b", "--target", "o"}, "nenhum"},
	} {
		if code, _, errs := runHk(t, x.env, append(append([]string{"push", "--yes"}, c.args...), "-c", x.cfg)...); code != 2 || !strings.Contains(errs, c.want) {
			t.Errorf("%v: %d %s", c.args, code, errs)
		}
	}
	if x.has("") {
		t.Error("algo foi enviado")
	}
}

// --target é dos projetos: no formato com um projeto só, o alvo continua sendo o argumento.
func TestTargetOptionNeedsProjects(t *testing.T) {
	f := setup(t, nil)
	for _, args := range [][]string{{"push", "--target", "local"}, {"push", "local", "outro"}, {"plan"}, {"pull", "local", "--target", "local"}, {"plan", "local", "--target", "local"}} {
		code, _, errs := run(t, false, append(args, "-c", f.cfg)...)
		want := "uso: deployer " + args[0] + " <alvo>"
		if slices.Contains(args, "--target") {
			want = "--target só vale com projects; " + want
		}
		if code != 2 || !strings.Contains(errs, want) {
			t.Errorf("%v: %d %s", args, code, errs)
		}
	}
}

// Um build que falha, mesmo no último projeto, não deixa nada subir.
func TestFailedBuildSendsNothing(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, _ map[string]any) { p["c"]["hooks"] = hk("local", "before", "exit 3") })
	code, out, errs := runHk(t, x.env, "push", "--yes", "--json", "-c", x.cfg)
	got, m := projs(t, out)
	if code != 1 || !slices.Equal(got, []string{"b>s not_started", "a>s not_started", "c>s failed"}) || x.dials != 0 || x.has("") {
		t.Fatalf("%d %v, %d conexões: %s", code, got, x.dials, errs)
	}
	if !strings.Contains(m[2]["error"].(string), "saída 3") || !strings.Contains(jsonOf(t, out)["error"].(string), "c → s") {
		t.Errorf("%s", out)
	}
}

func TestFailureStopsNextProjects(t *testing.T) {
	x := multiFx(t, nil)
	x.fk.failPath = "/a/"
	code, out, errs := runHk(t, x.env, "push", "--yes", "-c", x.cfg)
	if code != 1 || !x.has("b/b.txt") || x.has("c/c.txt") || len(x.locks()) != 0 {
		t.Fatalf("%d, travas %v: %s %s", code, x.locks(), out, errs)
	}
	for _, s := range []string{"concluído: b → s", "falhou: a → s", "não começou: c → s"} {
		if !strings.Contains(errs, s) {
			t.Errorf("falta %q em %s", s, errs)
		}
	}
	x.fk.failPath = ""
	code, out, _ = runHk(t, x.env, "push", "--yes", "--json", "-c", x.cfg)
	if got, m := projs(t, out); code != 0 || len(m[0]["result"].(map[string]any)["uploaded"].([]any)) != 0 || !x.has("c/c.txt") {
		t.Errorf("não continuou de onde parou: %d %v", code, got)
	}
}

// Uma trava ocupada em qualquer projeto para tudo antes de enviar, e solta as que já foram pegas.
func TestLockedProjectStopsAll(t *testing.T) {
	x := multiFx(t, nil)
	if code, _, errs := runHk(t, x.env, "push", "c", "--yes", "-c", x.cfg); code != 0 {
		t.Fatal(errs)
	}
	dirs, _ := filepath.Glob(filepath.Join(filepath.FromSlash(x.stateDir), "*"))
	lock := filepath.Join(dirs[0], "lock")
	write(t, lock, `{"host":"outra","pid":1,"time":"`+time.Now().UTC().Format(time.RFC3339)+`","token":"y"}`)
	code, out, errs := runHk(t, x.env, "push", "--yes", "--json", "-c", x.cfg)
	if got, _ := projs(t, out); code != 3 || got[2] != "c>s failed" || !strings.Contains(errs, "c → s: alvo em uso por outra") || x.has("b") {
		t.Fatalf("%d %v %s", code, got, errs)
	}
	if l := x.locks(); !slices.Equal(l, []string{lock}) {
		t.Errorf("travas %v", l)
	}
}

func TestProjectsAskOnce(t *testing.T) {
	x := multiFx(t, nil)
	x.env.IsTTY = func() bool { return true }
	push := func(answer string) (int, string) {
		var out, errb strings.Builder
		code := MainEnv([]string{"push", "-c", x.cfg}, strings.NewReader(answer), &out, &errb, x.env)
		return code, out.String()
	}
	if code, out := push("n\n"); code != 1 || strings.Count(out, "Aplicar?") != 1 || strings.Index(out, "Plano para c → s") > strings.Index(out, "Aplicar?") || x.has("") || len(x.locks()) != 0 {
		t.Fatalf("%d %s", code, out)
	}
	if code, out := push("s\n"); code != 0 || strings.Count(out, "Aplicar?") != 1 || !x.has("c/c.txt") {
		t.Fatalf("%d %s", code, out)
	}
	if code, out := push(""); code != 0 || strings.Contains(out, "Aplicar?") {
		t.Fatalf("sem mudança não há pergunta: %d %s", code, out)
	}
}

// O build é do projeto, não do alvo: roda uma vez, antes do primeiro alvo e depois do último.
func TestLocalHooksRunOncePerProject(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, targets map[string]any) {
		targets["s2"] = targets["s"].(map[string]any)
		s2 := obj{}
		for k, v := range targets["s"].(map[string]any) {
			s2[k] = v
		}
		s2["path"] = s2["path"].(string) + "2"
		targets["s2"] = s2
		p["a"]["targets"] = []string{"s", "s2"}
		p["a"]["exclude"] = []string{"ordem.txt"}
		p["a"]["hooks"] = obj{"local": obj{"before": []string{"echo antes>>ordem.txt"}, "after": []string{"echo depois>>ordem.txt"}}, "remote": obj{"after": []string{"r"}}}
	})
	x.fk.on = map[string]func(){"r": func() {
		f, _ := os.OpenFile(filepath.Join(x.root, "a", "ordem.txt"), os.O_APPEND|os.O_WRONLY, 0)
		f.WriteString("remoto\n")
		f.Close()
	}}
	for _, n := range []string{"1", "2"} { // na segunda vez não há o que enviar, e os comandos rodam igual
		if code, _, errs := runHk(t, x.env, "push", "a", "--yes", "-c", x.cfg); code != 0 {
			t.Fatal(errs)
		}
		b, _ := os.ReadFile(filepath.Join(x.root, "a", "ordem.txt"))
		if got := lines(string(b)); !slices.Equal(got, []string{"antes", "remoto", "remoto", "depois"}) {
			t.Fatalf("%s: %q", n, got)
		}
		os.Remove(filepath.Join(x.root, "a", "ordem.txt"))
	}
}

func TestProjectDestinations(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(p map[string]obj)
		want string // "" = aceito
	}{
		"iguais": {func(p map[string]obj) { p["a"]["to"] = "b" }, "o mesmo destino"},
		"dentro": {func(p map[string]obj) { p["b"] = obj{"path": "../b", "targets": []string{"s"}} }, `"/a/"`},
		"dentro, excluído": {func(p map[string]obj) {
			p["b"] = obj{"path": "../b", "targets": []string{"s"}, "exclude": []string{"/a/", "/c/"}}
		}, ""},
		"folders dentro do outro": {func(p map[string]obj) { outer(p, "/a/"); p["b"]["folders"] = obj{"a/x": "0755"} }, "folders"},
		"folders cria a do outro": {func(p map[string]obj) { outer(p, "/a/"); p["b"]["folders"] = obj{"a": "0755"} }, ""},
		"nome parecido":           {func(p map[string]obj) { p["a"]["to"] = "bb" }, ""},
		"fundo":                   {func(p map[string]obj) { p["a"]["to"] = "b/x/y" }, `"/x/y/"`},
	} {
		x := multiFx(t, func(p map[string]obj, _ map[string]any) { c.edit(p) })
		for _, cmd := range []string{"validate", "plan"} {
			code, _, errs := runHk(t, x.env, cmd, "-c", x.cfg)
			if c.want == "" && code != 0 || c.want != "" && (code != 2 || !strings.Contains(errs, c.want)) {
				t.Errorf("%s, %s: %d %s", name, cmd, code, errs)
			}
		}
		// pedir só um não esconde o conflito: os dois brigariam pelos mesmos arquivos no push seguinte
		if code, _, _ := runHk(t, x.env, "push", "b", "--yes", "-c", x.cfg); (code == 2) != (c.want != "") {
			t.Errorf("%s, push b: %d", name, code)
		}
	}
}

// --mirror num projeto não toca os arquivos nem o histórico dos que moram dentro do destino dele.
func TestMirrorKeepsOtherProjects(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, targets map[string]any) {
		s := targets["s"].(map[string]any)
		s["state_dir"] = s["path"].(string) + "/.estado"
		p["b"] = obj{"path": "../b", "targets": []string{"s"}, "exclude": []string{"/a/", "/c/"}}
	})
	if code, _, errs := runHk(t, x.env, "push", "--yes", "-c", x.cfg); code != 0 {
		t.Fatal(errs)
	}
	write(t, filepath.Join(filepath.FromSlash(x.dst), "sobra.txt"), "x")
	code, out, errs := runHk(t, x.env, "push", "b", "--mirror", "--yes", "--json", "-c", x.cfg)
	_, m := projs(t, out)
	if del := planList(t, m[0], "delete"); code != 0 || !slices.Equal(del, []string{"sobra.txt"}) {
		t.Fatalf("%d apaga %v: %s", code, del, errs)
	}
	st, _ := filepath.Glob(filepath.Join(filepath.FromSlash(x.dst), ".estado", "*", "manifest-*"))
	if !x.has("a/a.txt") || !x.has("c/c.txt") || len(st) < 3 {
		t.Errorf("sobrou %v", st)
	}
}

// send_as vence o exclude e a cópia da origem com o mesmo nome; a origem não sobe também com o próprio nome.
func TestSendAsOnlyUnderNewName(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, _ map[string]any) {
		p["a"]["send_as"], p["a"]["exclude"] = obj{".env.production": ".env"}, []string{".env"}
	})
	write(t, filepath.Join(x.root, "a", ".env.production"), "PROD")
	write(t, filepath.Join(x.root, "a", ".env"), "DEV")
	code, out, errs := runHk(t, x.env, "push", "a", "--yes", "-c", x.cfg)
	b, _ := os.ReadFile(filepath.Join(filepath.FromSlash(x.dst), "a", ".env"))
	if code != 0 || string(b) != "PROD" || x.has("a/.env.production") || !strings.Contains(out, "Arquivos de send_as (1):\n  + .env.production → .env") {
		t.Fatalf("%d %q %s %s", code, b, out, errs)
	}
	os.Remove(filepath.Join(x.root, "a", ".env.production"))
	if code, _, errs := runHk(t, x.env, "push", "a", "--yes", "-c", x.cfg); code != 2 || !strings.Contains(errs, "send_as") {
		t.Errorf("origem ausente: %d %s", code, errs)
	}
}

func js(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Um projeto no topo do alvo e outro numa subpasta: ps["b"] fica sem "to".
func outer(p map[string]obj, exclude ...string) {
	p["b"] = obj{"path": "../b", "targets": []string{"s"}, "exclude": append([]string{"/c/"}, exclude...)}
}

// A mesma pasta com dois builds diferentes mandaria o último para os dois destinos.
func TestSameSourceDifferentBuilds(t *testing.T) {
	builds := func(a, b string) *multi {
		return multiFx(t, func(p map[string]obj, _ map[string]any) {
			p["a"]["path"] = "../b"
			p["a"]["hooks"], p["b"]["hooks"] = hk("local", "before", a), hk("local", "before", b)
		})
	}
	x := builds("echo TESTE>out.txt", "echo PROD>out.txt")
	for _, cmd := range []string{"plan", "push"} {
		if code, _, errs := runHk(t, x.env, cmd, "-c", x.cfg); code != 2 || !strings.Contains(errs, "hooks.local.before") || x.has("") {
			t.Errorf("%s: %d %s", cmd, code, errs)
		}
	}
	for _, n := range []string{"b", "a"} {
		if code, _, errs := runHk(t, x.env, "push", n, "--yes", "-c", x.cfg); code != 0 {
			t.Errorf("só %s: %d %s", n, code, errs)
		}
	}
	x = builds("echo IGUAL>out.txt", "echo IGUAL>out.txt")
	if code, _, errs := runHk(t, x.env, "push", "--yes", "-c", x.cfg); code != 0 {
		t.Errorf("o mesmo build: %d %s", code, errs)
	}
}

func TestSendAsOriginStaysOutOfOtherProjects(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, _ map[string]any) {
		p["a"]["path"] = "../b"
		p["b"]["send_as"], p["a"]["send_as"] = obj{".env.production": ".env"}, obj{".env.test": ".env"}
	})
	write(t, filepath.Join(x.root, "b", ".env.production"), "PROD")
	write(t, filepath.Join(x.root, "b", ".env.test"), "TESTE")
	if code, _, errs := runHk(t, x.env, "push", "--yes", "-c", x.cfg); code != 0 {
		t.Fatal(errs)
	}
	for _, f := range []string{"a/.env.production", "b/.env.production", "a/.env.test", "b/.env.test"} {
		if x.has(f) {
			t.Errorf("%s subiu", f)
		}
	}
	if !x.has("a/.env") || !x.has("b/.env") {
		t.Error("faltou o .env")
	}
}

// Variável ausente num hook não esconde um destino que se conhece: o --mirror do projeto de fora o apagaria.
func TestDestinationsWithMissingVariable(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, _ map[string]any) {
		outer(p)
		p["a"]["hooks"] = hk("remote", "after", "x ${DEPLOYER_TESTE_AUSENTE}")
	})
	if code, _, errs := runHk(t, x.env, "push", "b", "--mirror", "--yes", "-c", x.cfg); code != 2 || !strings.Contains(errs, `"/a/"`) {
		t.Errorf("%d %s", code, errs)
	}
}

// O valor de ${VAR} no path pode ser segredo: não sai na mensagem.
func TestDestinationMessageHidesVariable(t *testing.T) {
	t.Setenv("DEPLOYER_TESTE_P", "valor-secreto")
	x := multiFx(t, func(p map[string]obj, targets map[string]any) {
		s2 := obj{}
		for k, v := range targets["s"].(map[string]any) {
			s2[k] = v
		}
		s2["path"] = s2["path"].(string) + "/${DEPLOYER_TESTE_P}"
		targets["s2"] = s2
		outer(p)
		p["a"] = obj{"path": "../a", "targets": []string{"s2"}}
	})
	if code, _, errs := runHk(t, x.env, "validate", "-c", x.cfg); code != 2 || !strings.Contains(errs, "a → s2") || strings.Contains(errs, "secreto") {
		t.Errorf("%d %s", code, errs)
	}
}

// send_as vence o exclude: excluir a pasta do outro projeto não impede de gravar nela.
func TestSendAsInsideOtherProject(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, _ map[string]any) {
		outer(p, "/a/")
		p["b"]["send_as"] = obj{"b.txt": "a/a.txt"}
	})
	if code, _, errs := runHk(t, x.env, "push", "--yes", "-c", x.cfg); code != 2 || !strings.Contains(errs, "send_as") || x.has("") {
		t.Errorf("%d %s", code, errs)
	}
}

func localTarget(p string) obj { return obj{"type": "local", "path": p} }

func TestLocalDestinationCase(t *testing.T) {
	edit := func(ex string) *multi {
		return multiFx(t, func(p map[string]obj, targets map[string]any) {
			targets["s"] = localTarget("../saida")
			outer(p, ex)
			p["a"]["to"] = "Api"
		})
	}
	if x := edit("/Api/"); true {
		if code, _, errs := runHk(t, x.env, "validate", "-c", x.cfg); code != 0 {
			t.Errorf("%d %s", code, errs)
		}
	}
	x := edit("/api/")
	if code, _, errs := runHk(t, x.env, "validate", "-c", x.cfg); code != 2 || !strings.Contains(errs, `"/Api/"`) {
		t.Errorf("%d %s", code, errs)
	}
}

// Publicar em cima da origem de outro projeto apagaria o trabalho dele com --mirror. Dentro dela, como o site que
// recebe a pasta de outro build, continua valendo.
func TestLocalDestinationOverOtherSource(t *testing.T) {
	for path, want := range map[string]int{"../b": 2, "../b/docs": 0} {
		x := multiFx(t, func(p map[string]obj, targets map[string]any) {
			targets["l"] = localTarget(path)
			p["a"] = obj{"path": "../a", "targets": []string{"l"}}
		})
		for _, args := range [][]string{{"validate"}, {"push", "a", "--mirror", "--yes"}} {
			code, _, errs := runHk(t, x.env, append(args, "-c", x.cfg)...)
			if _, err := os.Stat(filepath.Join(x.root, "b", "b.txt")); code != want || err != nil {
				t.Errorf("%s %v: %d %v %s", path, args, code, err, errs)
			}
		}
	}
}

func TestMirrorKeepsOtherStateDir(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, targets map[string]any) {
		s := targets["s"].(map[string]any)
		s2 := obj{}
		for k, v := range s {
			s2[k] = v
		}
		s["state_dir"], s2["state_dir"] = s["path"].(string)+"/.e1", s["path"].(string)+"/.e2"
		targets["s2"] = s2
		outer(p, "/a/")
		p["a"]["targets"] = []string{"s2"}
	})
	for _, args := range [][]string{{"push", "--yes"}, {"push", "b", "--mirror", "--yes"}} {
		if code, _, errs := runHk(t, x.env, append(args, "-c", x.cfg)...); code != 0 {
			t.Fatal(errs)
		}
	}
	if st, _ := filepath.Glob(filepath.Join(filepath.FromSlash(x.dst), ".e2", "*", "manifest-*")); len(st) != 1 {
		t.Errorf("o histórico de a sumiu: %v", st)
	}
}

// Falta a variável que diz onde está o histórico de outro envio: o --mirror não saberia o que poupar.
func TestMirrorRefusesUnknownOtherStateDir(t *testing.T) {
	const v = "${DEPLOYER_TESTE_AUSENTE}"
	for name, c := range map[string]struct {
		field, state string // state: depois do path do alvo; "=" é o state_dir do próprio alvo
		code         int
	}{
		"state_dir":                   {"state_dir", "", 2},
		"host, histórico no destino":  {"host", "/b/.st", 2},
		"port, histórico no destino":  {"port", "/b/.st", 2},
		"host, histórico em outro":    {"host", "/fora", 0},
		"host, o mesmo state_dir meu": {"host", "=", 0},
	} {
		t.Run(name, func(t *testing.T) {
			x := multiFx(t, func(p map[string]obj, targets map[string]any) {
				s := targets["s"].(map[string]any)
				s2 := obj{}
				for k, val := range s {
					s2[k] = val
				}
				if c.state != "=" {
					s2["state_dir"] = s["path"].(string) + c.state
				}
				s2[c.field] = v
				targets["s2"] = s2
				p["a"]["targets"] = []string{"s2"}
			})
			code, _, errs := runHk(t, x.env, "push", "b", "--mirror", "--yes", "-c", x.cfg)
			if code != c.code || code == 2 && (x.dials != 0 || !strings.Contains(errs, v+" ("+c.field+") em a → s2")) {
				t.Errorf("%d, %d conexões: %s", code, x.dials, errs)
			}
			if code, _, errs := runHk(t, x.env, "push", "b", "--yes", "-c", x.cfg); code != 0 {
				t.Errorf("sem --mirror: %d %s", code, errs)
			}
		})
	}
}

// O outro alvo do mesmo projeto também é outro destino: num CI por ambiente só há as variáveis de um.
func TestMirrorRefusesUnresolvedTargetOfSameProject(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, targets map[string]any) {
		s2 := obj{}
		for k, val := range targets["s"].(map[string]any) {
			s2[k] = val
		}
		s2["path"] = "${DEPLOYER_TESTE_AUSENTE}"
		targets["s2"] = s2
		p["a"]["targets"] = []string{"s", "s2"}
	})
	code, _, errs := runHk(t, x.env, "push", "a", "--target", "s", "--mirror", "--yes", "-c", x.cfg)
	if code != 2 || !strings.Contains(errs, "(path) em a → s2") {
		t.Errorf("%d %s", code, errs)
	}
}

// Entre o plano e a vez de um projeto passa o envio inteiro dos anteriores: a trava é relida antes de começar.
func TestLostLockBeforeNextProject(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, _ map[string]any) { p["b"]["hooks"] = hk("remote", "after", "assume") })
	if code, _, errs := runHk(t, x.env, "push", "c", "--yes", "-c", x.cfg); code != 0 {
		t.Fatal(errs)
	}
	dirs, _ := filepath.Glob(filepath.Join(filepath.FromSlash(x.stateDir), "*"))
	lock := filepath.Join(dirs[0], "lock")
	write(t, filepath.Join(x.root, "c", "c.txt"), "novo conteúdo")
	x.fk.on = map[string]func(){"assume": func() {
		write(t, lock, `{"host":"outra","time":"`+time.Now().UTC().Format(time.RFC3339)+`","token":"y"}`)
	}}
	code, out, errs := runHk(t, x.env, "push", "b", "c", "--yes", "--json", "-c", x.cfg)
	b, _ := os.ReadFile(filepath.Join(filepath.FromSlash(x.dst), "c", "c.txt"))
	if got, _ := projs(t, out); code != 1 || !slices.Equal(got, []string{"b>s done", "c>s failed"}) || string(b) != "c" {
		t.Errorf("%d %v %q %s", code, got, b, errs)
	}
}

func TestConnectionWarningGoesToWhoConnected(t *testing.T) {
	x := multiFx(t, nil)
	if code, _, errs := runHk(t, x.env, "push", "a", "--yes", "-c", x.cfg); code != 0 {
		t.Fatal(errs)
	}
	x.fk.warns = []string{"AVISO DO LOGIN"}
	_, out, _ := runHk(t, x.env, "push", "b", "a", "--yes", "--json", "-c", x.cfg)
	_, m := projs(t, out)
	if w := js(t, m[0]["warnings"]); !strings.Contains(w, "LOGIN") {
		t.Errorf("b: %s", w)
	}
	if w := js(t, m[1]["warnings"]); strings.Contains(w, "LOGIN") {
		t.Errorf("a: %s", w)
	}
}

// Enquanto um projeto sobe, a trava dos que esperam é regravada: é o que mantém viva a conexão parada deles.
func TestWaitingProjectKeepsItsLockFresh(t *testing.T) {
	old := state.RenewEvery
	state.RenewEvery = 20 * time.Millisecond
	defer func() { state.RenewEvery = old }()
	x := multiFx(t, func(p map[string]obj, _ map[string]any) { p["b"]["hooks"] = hk("remote", "after", "demora") })
	renewed := map[string]bool{}
	x.fk.on = map[string]func(){"demora": func() {
		was := map[string]time.Time{}
		for end := time.Now().Add(3 * time.Second); len(renewed) < 3 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			for _, l := range x.locks() {
				if fi, err := os.Stat(l); err == nil {
					if !was[l].IsZero() && !fi.ModTime().Equal(was[l]) {
						renewed[l] = true
					}
					was[l] = fi.ModTime()
				}
			}
		}
	}}
	if code, _, errs := runHk(t, x.env, "push", "--yes", "-c", x.cfg); code != 0 || len(renewed) != 3 {
		t.Errorf("%d, renovadas %d: %s", code, len(renewed), errs)
	}
}

func TestUsageErrorInJSON(t *testing.T) {
	f := setup(t, nil)
	_, out, _ := run(t, false, "push", "local", "outro", "--dry-run", "--json", "-c", f.cfg)
	if j := jsonOf(t, out); j["command"] != "push" || j["target"] != "" {
		t.Errorf("%v %v", j["command"], j["target"])
	}
}

// Destino que não se sabe qual é, por variável ausente num envio não pedido: o --mirror apagaria a pasta dele.
func TestMirrorRefusesUnresolvedDestination(t *testing.T) {
	const v = "${DEPLOYER_TESTE_AUSENTE}"
	for name, c := range map[string]struct {
		set  obj    // o que muda na cópia s2 do alvo, usada só pelo projeto c
		to   string // o "to" de c
		in   string // "": a, b e c em pastas irmãs; senão, "a" ou "c" é o projeto de fora, com esse exclude
		ex   string
		code int
		vars string // o que a mensagem cita
	}{
		"host":                           {set: obj{"host": v}, to: "a", code: 2, vars: v + " (host)"},
		"user":                           {set: obj{"user": v}, to: "a", code: 2, vars: v + " (user)"},
		"porta":                          {set: obj{"port": v}, to: "a", code: 2, vars: v + " (port)"},
		"path":                           {set: obj{"path": v}, to: "c", code: 2, vars: v + " (path)"},
		"porta definida, falta o user":   {set: obj{"port": "${DEPLOYER_TESTE_PORTA}", "user": v}, to: "a", code: 2, vars: v + " (user)"},
		"host e outra pasta":             {set: obj{"host": v}, to: "c"},
		"outro host":                     {set: obj{"host": "outro.example", "path": v}, to: "a"},
		"outra porta":                    {set: obj{"port": 23, "path": v}, to: "a"},
		"outro usuário":                  {set: obj{"user": "outro", "path": v}, to: "a"},
		"outro tipo":                     {set: obj{"type": "ftp", "path": v}, to: "a"},
		"dentro, excluído":               {set: obj{"host": v}, to: "c", in: "a", ex: "/c/"},
		"dentro, sem excluir":            {set: obj{"host": v}, to: "c", in: "a", ex: "/x/", code: 2, vars: v + " (host)"},
		"em volta, excluindo o pedido":   {set: obj{"host": v}, to: "a", in: "c", ex: "/a/"},
		"em volta, sem excluir o pedido": {set: obj{"host": v}, to: "a", in: "c", ex: "/x/", code: 2, vars: v + " (host)"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("DEPLOYER_TESTE_PORTA", "2222")
			x := multiFx(t, func(p map[string]obj, targets map[string]any) {
				s := targets["s"].(map[string]any)
				s["port"] = 2222
				if name == "outra porta" {
					s["port"] = 22
				}
				s2 := obj{}
				for k, val := range s {
					s2[k] = val
				}
				for k, val := range c.set {
					s2[k] = val
				}
				targets["s2"] = s2
				p["c"]["targets"], p["c"]["to"] = []string{"s2"}, c.to
				if c.in != "" {
					delete(p[c.in], "to")
					p[c.in]["exclude"] = []string{c.ex}
				}
				if c.in == "c" { // b não pode ficar dentro de c sem ser excluído
					delete(p, "b")
				}
				if c.in == "a" {
					p["a"]["exclude"] = []string{c.ex, "/b/"}
				}
			})
			code, _, errs := runHk(t, x.env, "push", "a", "--mirror", "--yes", "-c", x.cfg)
			if code != c.code {
				t.Fatalf("saída %d, queria %d: %s", code, c.code, errs)
			}
			if c.code == 2 {
				wantAll(t, errs, "--mirror recusado", "c → s2", c.vars, "a → s")
				if x.dials != 0 || x.has("") || strings.Contains(errs, "2222") || strings.Contains(errs, "h.example") {
					t.Errorf("conexões %d: %s", x.dials, errs)
				}
				if code, _, errs := runHk(t, x.env, "plan", "a", "-c", x.cfg); code != 0 { // sem --mirror nada muda
					t.Errorf("sem --mirror: %d %s", code, errs)
				}
			}
		})
	}
}

// Em alvo local o path ausente pode ser qualquer pasta desta máquina.
func TestMirrorRefusesUnresolvedLocalPath(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, targets map[string]any) {
		targets["s"], targets["l"] = localTarget("../saida"), localTarget("${DEPLOYER_TESTE_AUSENTE}")
		p["c"]["targets"] = []string{"l"}
	})
	if code, _, errs := runHk(t, x.env, "push", "a", "--mirror", "--yes", "-c", x.cfg); code != 2 || !strings.Contains(errs, "c → l") {
		t.Errorf("%d %s", code, errs)
	}
	if code, _, errs := runHk(t, x.env, "push", "a", "--yes", "-c", x.cfg); code != 0 {
		t.Errorf("%d %s", code, errs)
	}
}
