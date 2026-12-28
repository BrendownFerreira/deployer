package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// pullMulti é o multiFx com a origem "logs" no projeto a, que grava em in/logs.
func pullMulti(t *testing.T, edit func(p map[string]obj, targets map[string]any)) *multi {
	t.Helper()
	x := multiFx(t, func(p map[string]obj, targets map[string]any) {
		p["a"]["pull"] = obj{"logs": obj{"path": "logs", "to": "in/logs"}}
		p["a"]["exclude"] = []string{"/in/"}
		if edit != nil {
			edit(p, targets)
		}
	})
	put(t, x.fx, "a/logs/x.log", "x", 0)
	return x
}

// otherTarget copia o alvo "s" como name, com outro path no mesmo servidor.
func otherTarget(targets map[string]any, name string) {
	o := obj{}
	for k, v := range targets["s"].(map[string]any) {
		o[k] = v
	}
	o["path"] = o["path"].(string) + name
	targets[name] = o
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestPullProject(t *testing.T) {
	x := pullMulti(t, nil)
	code, out, errs := runHk(t, x.env, "pull", "a", "--yes", "--json", "-c", x.cfg)
	if code != 0 {
		t.Fatalf("%d %s %s", code, out, errs)
	}
	j := jsonOf(t, out)
	if j["project"] != "a" || j["target"] != "s" || j["plan"] == nil || len(j["result"].(obj)["downloaded"].([]any)) != 1 {
		t.Errorf("%s", out)
	}
	if !exists(filepath.Join(x.root, "a", "in", "logs", "x.log")) || exists(filepath.Join(x.src, "in")) || exists(filepath.Join(x.root, "b", "in")) {
		t.Error("o destino é a pasta do projeto")
	}
	code, out, _ = runHk(t, x.env, "pull", "a", "--yes", "--json", "-c", x.cfg)
	if j = jsonOf(t, out); code != 0 || len(j["result"].(obj)["downloaded"].([]any)) != 0 {
		t.Errorf("baixou de novo: %d %s", code, out)
	}
	_, out, errs = runHk(t, x.env, "trust", "-c", x.cfg)
	wantAll(t, out+errs, "projeto a:", "pull logs: ", filepath.Join(x.root, "a", "in", "logs"))
}

func TestPullProjectSelection(t *testing.T) {
	x := pullMulti(t, func(p map[string]obj, targets map[string]any) {
		otherTarget(targets, "o")
		otherTarget(targets, "z")
		p["a"]["targets"] = []string{"s", "o"}
	})
	put(t, x.fx, "../dsto/a/logs/o.log", "o", 0)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"nada"}, `projeto "nada" não existe (projetos: b, a, c)`},
		{[]string{"s"}, "--target s"},
		{[]string{"a"}, `projeto "a" tem mais de um alvo: use --target (alvos: s, o)`},
		{[]string{"a", "--target", "z"}, `projeto "a" não usa o alvo "z" (alvos dele: s, o)`},
		{[]string{"a", "--target", "nada"}, `alvo "nada" não existe`},
		{[]string{"b"}, `projeto "b": `},
	} {
		if code, _, errs := runHk(t, x.env, append(append([]string{"pull"}, c.args...), "--yes", "-c", x.cfg)...); code != 2 || !strings.Contains(errs, c.want) {
			t.Errorf("%v: %d %s", c.args, code, errs)
		}
	}
	if x.dials != 0 {
		t.Error("conectou")
	}
	code, out, errs := runHk(t, x.env, "pull", "a", "--target", "o", "--yes", "--json", "-c", x.cfg)
	if code != 0 || jsonOf(t, out)["target"] != "o" || !exists(filepath.Join(x.root, "a", "in", "logs", "o.log")) {
		t.Errorf("%d %s %s", code, out, errs)
	}
}

// O "to" de um projeto pode cair no source de outro: a regra confere o arquivo inteiro.
func TestPullChecksEveryProject(t *testing.T) {
	var b obj
	edit := func(exclude ...string) func(map[string]obj, map[string]any) {
		return func(p map[string]obj, targets map[string]any) {
			otherTarget(targets, "o")
			b = obj{"path": "..", "to": "b", "targets": []string{"s", "o"}}
			if exclude != nil {
				b["exclude"] = exclude
			}
			p["b"] = b
		}
	}
	x := pullMulti(t, edit())
	code, _, errs := runHk(t, x.env, "pull", "a", "--yes", "-c", x.cfg)
	wantAll(t, errs, `o próximo push de "b" para "s", "o" enviaria o que veio do servidor; acrescente ao exclude do projeto "b" no deployer.json:`, "\n  \"/a/in/\"\n")
	if code != 2 || strings.Count(errs, `"/a/in/"`) != 1 || strings.Contains(errs, `projeto "a" no`) || exists(filepath.Join(x.root, "a", "in")) {
		t.Fatalf("%d %s", code, errs)
	}
	x = pullMulti(t, edit("/a/in/"))
	if code, _, errs := runHk(t, x.env, "pull", "a", "--yes", "-c", x.cfg); code != 0 || !exists(filepath.Join(x.root, "a", "in", "logs", "x.log")) {
		t.Fatalf("com a linha: %d %s", code, errs)
	}
	x = pullMulti(t, func(p map[string]obj, _ map[string]any) {
		p["c"]["path"], p["c"]["exclude"] = "../a", []string{"${FALTA}"}
	})
	if code, _, errs := runHk(t, x.env, "pull", "a", "--yes", "-c", x.cfg); code != 2 || !strings.Contains(errs, `projeto "c"`) || !strings.Contains(errs, "FALTA") {
		t.Errorf("variável: %d %s", code, errs)
	}
}

func TestPullProjectHooks(t *testing.T) {
	x := pullMulti(t, func(p map[string]obj, _ map[string]any) {
		p["a"]["pull"] = obj{"logs": obj{"path": "logs", "to": "in/logs", "hooks": obj{
			"local":  obj{"after": []string{"echo x>marca.txt"}},
			"remote": obj{"after": []string{"ra"}},
		}}}
	})
	code, _, errs := runHk(t, x.env, "pull", "a", "--yes", "-c", x.cfg)
	if code != 0 || !exists(filepath.Join(x.root, "a", "marca.txt")) || exists(filepath.Join(x.src, "marca.txt")) {
		t.Fatalf("%d %s", code, errs)
	}
	if len(x.fk.cmds) != 1 || !strings.Contains(x.fk.cmds[0], "/dst/a' || exit 1; ra") {
		t.Errorf("%q", x.fk.cmds)
	}
}

// Com o projeto acima da pasta do deployer.json, um "to" poderia conter o próprio config.
func TestPullNeverOverwritesConfig(t *testing.T) {
	x := pullMulti(t, func(p map[string]obj, _ map[string]any) {
		p["a"]["path"] = ".."
		p["a"]["pull"] = obj{"logs": obj{"path": "logs", "to": "src"}}
	})
	for _, args := range [][]string{{"pull", "a", "--yes"}, {"validate"}} {
		if code, _, errs := runHk(t, x.env, append(args, "-c", x.cfg)...); code != 2 || !strings.Contains(errs, "arquivo de configuração") {
			t.Errorf("%v: %d %s", args, code, errs)
		}
	}
}

func explainFx(t *testing.T, edit func(p map[string]obj, targets map[string]any)) *multi {
	t.Helper()
	x := multiFx(t, func(p map[string]obj, targets map[string]any) {
		otherTarget(targets, "o")
		p["a"]["targets"] = []string{"s", "o"}
		p["a"]["exclude"] = []string{".env*", "/uploads/*"}
		p["a"]["send_as"] = obj{".env.production": ".env", "../segredo.env": obj{"to": "conf/s.env", "if_exists": "keep"}}
		p["a"]["folders"] = obj{"uploads": "2775", "logs": obj{"mode": "g+w", "if_exists": "keep"}}
		p["a"]["symlinks"] = obj{"public_html": "public"}
		if edit != nil {
			edit(p, targets)
		}
	})
	write(t, filepath.Join(x.root, "a", ".env.production"), "P")
	write(t, filepath.Join(x.root, "segredo.env"), "S")
	write(t, filepath.Join(x.root, "a", "public", "i.php"), "i")
	return x
}

func TestExplainProject(t *testing.T) {
	x := explainFx(t, func(p map[string]obj, _ map[string]any) {
		p["a"]["permissions"] = obj{"owner": obj{".env": "app", "uploads/": ":www-data", "*.txt": "u:g", "i.php": "u"}}
	})
	for arg, want := range map[string][]string{
		".env.production":   {"enviado por send_as como .env\n", "modo final: 0600", "dono: app\n"},
		"../segredo.env":    {"enviado por send_as como conf/s.env (só se não existir no destino)\n"},
		".env":              {"  enviado por send_as, de .env.production\n", "modo final: 0600", "dono: app\n"},
		"a.txt":             {"  incluído\n", "modo final: 0644", "dono: u:g\n"},
		"uploads":           {"criada por folders\n", "modo final: 2775", "dono: :www-data\n"},
		"logs/":             {"criada por folders (se já existir, fica como está)\n", "modo final: 0775"},
		"public_html":       {"link para public (symlinks)\n"},
		"public_html/x.php": {"excluído: fica dentro de public_html, que é um link (symlinks)\n"},
		".env.local":        {`excluído por ".env*"`},
		"public/i.php":      {"  incluído\n", "dono: u\n"},
	} {
		code, out, errs := runHk(t, x.env, "explain", arg, "--project", "a", "-c", x.cfg)
		if code != 0 {
			t.Errorf("%s: %d %s", arg, code, errs)
		}
		wantAll(t, out, want...)
		if arg == ".env.local" && strings.Contains(out, "dono:") || strings.HasPrefix(arg, "public_html") && strings.Contains(out, "modo final") {
			t.Errorf("%s: sobra em %s", arg, out)
		}
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "use --project (projetos: b, a, c)"},
		{[]string{"--project", "nada"}, `projeto "nada" não existe`},
		{[]string{"--project", "b", "--target", "o"}, `projeto "b" não usa o alvo "o"`},
	} {
		if code, _, errs := runHk(t, x.env, append(append([]string{"explain", "a.txt"}, c.args...), "-c", x.cfg)...); code != 2 || !strings.Contains(errs, c.want) {
			t.Errorf("%v: %d %s", c.args, code, errs)
		}
	}
	if code, _, errs := runHk(t, x.env, "explain", "a.txt", "--project", "a", "--target", "o", "-c", x.cfg); code != 0 {
		t.Errorf("%d %s", code, errs)
	}
	if x.dials != 0 {
		t.Error("o explain não conecta")
	}
}

// O modo que o explain mostra é o que o push grava no histórico.
func TestExplainMatchesPush(t *testing.T) {
	x := explainFx(t, nil)
	if code, _, errs := runHk(t, x.env, "push", "a", "--target", "s", "--yes", "-c", x.cfg); code != 0 {
		t.Fatal(errs)
	}
	l, _ := filepath.Glob(filepath.Join(filepath.FromSlash(x.stateDir), "*", "manifest-*"))
	var man struct{ Entries []struct{ Path, Mode string } }
	b, err := os.ReadFile(slices.Max(l))
	if err != nil || json.Unmarshal(b, &man) != nil {
		t.Fatal(l, err)
	}
	seen := 0
	for _, e := range man.Entries {
		arg := map[string]string{".env": ".env", "conf/s.env": "../segredo.env", "uploads": "uploads", "logs": "logs", "a.txt": "a.txt"}[e.Path]
		if arg == "" {
			continue
		}
		seen++
		_, out, _ := runHk(t, x.env, "explain", arg, "--project", "a", "-c", x.cfg)
		wantAll(t, out, "modo final: "+e.Mode)
	}
	if seen != 5 {
		t.Errorf("%d de 5 em %s", seen, b)
	}
}

func TestExplainProjectOption(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, _ map[string]any) { delete(p, "b"); delete(p, "c") })
	if code, out, errs := runHk(t, x.env, "explain", "a.txt", "-c", x.cfg); code != 0 || !strings.Contains(out, "incluído") {
		t.Errorf("um projeto só: %d %s", code, errs)
	}
	f := setup(t, nil)
	if code, _, errs := run(t, false, "explain", "a.txt", "--project", "a", "-c", f.cfg); code != 2 || !strings.Contains(errs, "--project só vale com projects") {
		t.Errorf("%d %s", code, errs)
	}
}

// pushedModes é o modo de cada caminho no histórico do último push.
func pushedModes(t *testing.T, x *multi) map[string]string {
	t.Helper()
	l, _ := filepath.Glob(filepath.Join(filepath.FromSlash(x.stateDir), "*", "manifest-*"))
	var man struct{ Entries []struct{ Path, Mode string } }
	b, err := os.ReadFile(slices.Max(l))
	if err != nil || json.Unmarshal(b, &man) != nil {
		t.Fatal(l, err)
	}
	out := map[string]string{}
	for _, e := range man.Entries {
		out[e.Path] = e.Mode
	}
	return out
}

func TestExplainSendAsDestination(t *testing.T) {
	t.Setenv("STAGE", "zzsegredo")
	x := explainFx(t, func(p map[string]obj, _ map[string]any) {
		p["a"]["send_as"].(obj)["${STAGE}.env"] = "x.env"
	})
	write(t, filepath.Join(x.root, "a", "zzsegredo.env"), "s")
	explain := func(arg string) string {
		code, out, errs := runHk(t, x.env, "explain", arg, "--project", "a", "-c", x.cfg)
		if code != 0 || strings.Contains(out+errs, "zzsegredo") {
			t.Errorf("%s: %d %s %s", arg, code, out, errs)
		}
		return out
	}
	const notSent = "o arquivo daqui com este nome não é enviado\n"
	if out := explain(".env"); !strings.Contains(out, "  enviado por send_as, de .env.production\n") || strings.Contains(out, notSent) {
		t.Error(out)
	}
	write(t, filepath.Join(x.root, "a", ".env"), "DEV")
	wantAll(t, explain(".env"), "  enviado por send_as, de .env.production\n", notSent)
	wantAll(t, explain("conf/s.env"), "  enviado por send_as, de ../segredo.env (só se não existir no destino)\n")
	wantAll(t, explain("x.env"), "  enviado por send_as, de ${STAGE}.env\n")
}

// Uma pasta excluída, ou que não existe aqui, é criada se folders, send_as ou symlinks precisam dela.
func TestExplainParentFolders(t *testing.T) {
	x := ownerFx(t, "", obj{
		"exclude": []string{"/up/", "/pub/", "/conf/"},
		"folders": obj{"up/deep": "2775"},
		"send_as": obj{".env.prod": "conf/s.env"},
		"permissions": obj{"rules": obj{"up/": "0750", "conf/": "0700"},
			"owner": obj{"up/": ":www-data", "conf/": "deploy"}},
	})
	write(t, filepath.Join(x.root, "a", ".env.prod"), "p")
	write(t, filepath.Join(x.root, "a", "conf", "local.txt"), "l") // a pasta existe aqui e está excluída
	_, owners, errs := x.send(t, 0)
	modes := pushedModes(t, x.multi)
	for dir, entry := range map[string]string{"up": "up/deep, de folders", "conf": "conf/s.env, de send_as"} {
		code, out, e := runHk(t, x.env, "explain", dir, "--project", "a", "-c", x.cfg)
		if code != 0 || modes[dir] == "" {
			t.Fatalf("%s: %d %q %s %s", dir, code, modes[dir], e, errs)
		}
		wantAll(t, out, "  criada por ser pai de "+entry+" (se já existir, fica como está)\n", "modo final: "+modes[dir]+"\n")
		for _, o := range owners {
			if p, who, _ := strings.Cut(o, " "); p == dir {
				wantAll(t, out, "  dono: "+who+"\n")
			}
		}
		if !strings.Contains(out, "dono:") || strings.Contains(out, "excluído") {
			t.Error(owners, out)
		}
	}
	y := multiFx(t, func(p map[string]obj, _ map[string]any) {
		p["a"]["exclude"], p["a"]["symlinks"] = []string{"/pub/"}, obj{"pub/link": "../a.txt"}
	})
	_, out, _ := runHk(t, y.env, "explain", "pub", "--project", "a", "-c", y.cfg)
	wantAll(t, out, "  criada por ser pai de pub/link, de symlinks (se já existir, fica como está)\n", "modo final: 0755")
}

// Sem --target o explain só cobra as variáveis do que ele usa.
func TestExplainProjectVariables(t *testing.T) {
	for name, c := range map[string]struct {
		key, val string
		code     int
	}{
		"conexão": {"", "", 0},
		"exclude": {"exclude", `["${FALTA}"]`, 2},
		"send_as": {"send_as", `{"${FALTA}.env":"x.env"}`, 2},
	} {
		x := multiFx(t, func(p map[string]obj, targets map[string]any) {
			targets["s"].(map[string]any)["host"] = "${VPS_HOST}"
			if c.key != "" {
				p["a"][c.key] = json.RawMessage(c.val)
			}
		})
		if code, _, errs := runHk(t, x.env, "explain", "a.txt", "--project", "a", "-c", x.cfg); code != c.code || code == 2 && !strings.Contains(errs, "FALTA") {
			t.Errorf("%s: %d %s", name, code, errs)
		}
		if code, _, errs := runHk(t, x.env, "explain", "a.txt", "--project", "a", "--target", "s", "-c", x.cfg); code != 2 {
			t.Errorf("%s com --target: %d %s", name, code, errs)
		}
	}
}

func TestPullPatternErrorNamesProject(t *testing.T) {
	x := pullMulti(t, func(p map[string]obj, _ map[string]any) { p["c"]["exclude"] = []string{"["} })
	if code, _, errs := runHk(t, x.env, "pull", "a", "--yes", "-c", x.cfg); code != 2 || !strings.Contains(errs, `projeto "c"`) {
		t.Errorf("%d %s", code, errs)
	}
}

func TestPullDestIsOtherSource(t *testing.T) {
	x := pullMulti(t, func(p map[string]obj, _ map[string]any) {
		p["b"]["path"], p["b"]["source"] = "../a", "in/logs"
		p["a"]["pull"] = obj{"logs": obj{"path": "novo", "to": "in/logs", "hooks": obj{"remote": obj{"before": []string{"mk"}}}}}
	})
	code, _, errs := runHk(t, x.env, "pull", "a", "--yes", "-c", x.cfg)
	if code != 2 || !strings.Contains(errs, `é a própria pasta source`) || !strings.Contains(errs, `(source do projeto "b")`) || len(x.fk.cmds) != 0 {
		t.Errorf("%d %s %q", code, errs, x.fk.cmds)
	}
}

// Com o arquivo recusado pelo Load, "target" não recebe o nome do projeto.
func TestPullJSONLoadError(t *testing.T) {
	x := pullMulti(t, func(p map[string]obj, _ map[string]any) { p["c"]["chave"] = 1 })
	for _, c := range []struct {
		args            []string
		target, project any
	}{
		{nil, "", "a"},
		{[]string{"--target", "s"}, "s", "a"},
	} {
		code, out, _ := runHk(t, x.env, append([]string{"pull", "a", "--json", "-c", x.cfg}, c.args...)...)
		if j := jsonOf(t, out); code != 2 || j["target"] != c.target || j["project"] != c.project {
			t.Errorf("%v: %d %s", c.args, code, out)
		}
	}
	write(t, x.cfg, `{"projects":`) // JSON quebrado: não há como saber o formato
	_, out, _ := runHk(t, x.env, "pull", "a", "--json", "-c", x.cfg)
	if j := jsonOf(t, out); j["target"] != "a" || j["project"] != nil {
		t.Error(out)
	}
}

// Com projects, a chave do config é send_as; sem, files. O resumo da confiança, o explain e os erros dizem a certa.
func TestProjectsSaySendAsNotFiles(t *testing.T) {
	t.Setenv("DEPLOYER_TESTE_ORIGEM", "a.txt")
	x := explainFx(t, func(p map[string]obj, _ map[string]any) { p["a"]["send_as"] = obj{"${DEPLOYER_TESTE_ORIGEM}": ".env"} })
	code, out, errs := runHk(t, x.env, "trust", "-c", x.cfg)
	if code != 0 || !strings.Contains(out, `${DEPLOYER_TESTE_ORIGEM} em send_as para ".env"`) || strings.Contains(out, "files") {
		t.Errorf("trust: %d %s %s", code, out, errs)
	}
	for _, arg := range []string{"a.txt", ".env"} {
		code, out, errs = runHk(t, x.env, "explain", arg, "--project", "a", "-c", x.cfg)
		if code != 0 || !strings.Contains(out, "    send_as ") || strings.Contains(out, "files") {
			t.Errorf("explain %s: %d %s %s", arg, code, out, errs)
		}
	}
	t.Setenv("DEPLOYER_TESTE_ORIGEM", "")
	for val, want := range map[string]string{"${DEPLOYER_TESTE_ORIGEM}": `send_as para ".env" vazio depois de ${...}`, "${": `send_as para ".env": ${...} inválido`} {
		x = explainFx(t, func(p map[string]obj, _ map[string]any) { p["a"]["send_as"] = obj{val: ".env"} })
		code, _, errs = runHk(t, x.env, "plan", "a", "-c", x.cfg)
		if code != 2 || !strings.Contains(errs, want) || strings.Contains(errs, "files") {
			t.Errorf("%q: %d %s", val, code, errs)
		}
	}
	y := multiFx(t, func(p map[string]obj, _ map[string]any) {
		for n := range p {
			delete(p[n], "path") // dentro da pasta do config não há o que confiar
		}
	})
	if _, out, _ := runHk(t, y.env, "trust", "-c", y.cfg); !strings.Contains(out, "send_as") || strings.Contains(out, "files") {
		t.Errorf("nada a confiar: %s", out)
	}
}

// Sem projects continua files, no resumo e no explain.
func TestSimpleFormatStillSaysFiles(t *testing.T) {
	t.Setenv("DEPLOYER_TESTE_ORIGEM", "a.txt")
	f := setup(t, func(_, tg map[string]any) { tg["files"] = obj{".env": "${DEPLOYER_TESTE_ORIGEM}"} })
	if _, out, _ := run(t, false, "trust", "-c", f.cfg); !strings.Contains(out, `em files[".env"]`) {
		t.Errorf("trust: %s", out)
	}
	if _, out, _ := run(t, false, "explain", ".env", "--target", "local", "-c", f.cfg); !strings.Contains(out, "    files ") {
		t.Errorf("explain: %s", out)
	}
	t.Setenv("DEPLOYER_TESTE_ORIGEM", "")
	if code, _, errs := run(t, false, "plan", "local", "-c", f.cfg); code != 2 || !strings.Contains(errs, `files[".env"] vazio`) {
		t.Errorf("plan: %d %s", code, errs)
	}
}
