package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Testes do que o deployer promete manter no destino: if_exists "keep", folders e o que um link não pode levar junto.

// reconf troca um trecho do deployer.json e confia no resultado.
func (x *multi) reconf(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(x.cfg)
	if err != nil || !strings.Contains(string(b), from) {
		t.Fatalf("config sem %s (%v)", from, err)
	}
	write(t, x.cfg, strings.Replace(string(b), from, to, 1))
	trustCfg(t, x.cfg)
}

func (x *multi) text(t *testing.T, want int, args ...string) string {
	t.Helper()
	code, out, errs := runHk(t, x.env, append(args, "-c", x.cfg)...)
	if code != want {
		t.Fatalf("%v: saída %d, queria %d: %s %s", args, code, want, out, errs)
	}
	return out + errs
}

func (x *multi) read(p string) string {
	b, _ := os.ReadFile(x.at(p))
	return string(b)
}

func keepEnv(t *testing.T, dest string, more obj) *multi {
	t.Helper()
	x := multiFx(t, func(p map[string]obj, _ map[string]any) {
		p["a"]["send_as"] = obj{".env.exemplo": obj{"to": dest, "if_exists": "keep"}}
		for k, v := range more {
			p["a"][k] = v
		}
	})
	write(t, filepath.Join(x.root, "a", ".env.exemplo"), "EXEMPLO")
	return x
}

// O arquivo que já existia nunca foi enviado, mas o histórico o guarda: nem saindo do config o --mirror o apaga.
func TestKeptFileOutlivesConfig(t *testing.T) {
	for _, sent := range []bool{false, true} { // sent: o resto já estava no ar, e o push com keep não tem o que fazer
		x := keepEnv(t, ".env", nil)
		key := js(t, obj{".env.exemplo": obj{"to": ".env", "if_exists": "keep"}})
		write(t, x.at(".env"), "PRODUCAO")
		if sent {
			x.reconf(t, `"send_as":`+key, `"send_as":{},"exclude":[".env*"]`)
			x.text(t, 0, "push", "a", "--yes")
			x.reconf(t, `"send_as":{},"exclude":[".env*"]`, `"send_as":`+key)
		}
		x.text(t, 0, "push", "a", "--yes")
		x.reconf(t, key, `{}`)
		x.text(t, 0, "push", "a", "--yes", "--mirror")
		if x.read(".env") != "PRODUCAO" {
			t.Errorf("sent=%v: apagou o .env de produção", sent)
		}
		x.reconf(t, `"send_as":{}`, `"send_as":{".env.exemplo":".env"}`)
		_, p, _ := x.push(t, 0) // o arquivo não é nosso: o plano avisa que passa por cima
		if l := p["untracked_overwritten"].([]any); x.read(".env") != "EXEMPLO" || len(l) != 1 {
			t.Errorf("sem keep: %q %v", x.read(".env"), l)
		}
	}
}

// Entre o plano e o envio há uma pergunta e um hook: o que surgiu nesse meio também fica.
func TestKeptFileCreatedDuringPush(t *testing.T) {
	x := keepEnv(t, ".env", obj{"hooks": hk("remote", "before", "gera-env")})
	x.fk.on = map[string]func(){"gera-env": func() { write(t, x.at(".env"), "PRODUCAO") }}
	out := x.text(t, 0, "push", "a", "--yes")
	if x.read(".env") != "PRODUCAO" || !strings.Contains(out, "if_exists") {
		t.Errorf("%q %s", x.read(".env"), out)
	}
	x.reconf(t, js(t, obj{".env.exemplo": obj{"to": ".env", "if_exists": "keep"}}), `{}`)
	x.fk.on = nil
	x.text(t, 0, "push", "a", "--yes", "--mirror")
	if x.read(".env") != "PRODUCAO" {
		t.Error("não ficou no histórico")
	}
}

func TestFolderOutlivesConfig(t *testing.T) {
	folders := js(t, obj{"up": "0775", "st/app": "0775"})
	x := multiFx(t, func(p map[string]obj, _ map[string]any) {
		p["a"]["folders"], p["a"]["exclude"] = obj{"up": "0775", "st/app": "0775"}, []string{"/st/app/"}
	})
	up := filepath.Join(x.root, "a", "up")
	os.MkdirAll(up, 0o755)
	x.text(t, 0, "push", "a", "--yes")
	x.reconf(t, folders, `{}`)
	write(t, filepath.Join(x.root, "a", "a.txt"), "mudou")
	x.text(t, 0, "push", "a", "--yes")
	os.RemoveAll(up)
	for range 2 {
		if out := x.text(t, 0, "push", "a", "--yes"); !x.has("a/up") || !x.has("a/st/app") || !strings.Contains(out, "Nada a fazer") {
			t.Errorf("apagou, ou não converge: %s", out)
		}
	}
}

// Num destino que ignora maiúsculas, o nome do config e o do disco são o mesmo item: --mirror não o apaga.
func TestMirrorKeepsOtherCase(t *testing.T) {
	x := keepEnv(t, "Conf.env", nil)
	write(t, x.at("conf.env"), "PRODUCAO")
	if x.text(t, 0, "push", "a", "--yes", "--mirror"); x.read("conf.env") != "PRODUCAO" {
		t.Error("apagou o arquivo de keep")
	}
	x = linksFx(t, obj{"Atual": "public"}, nil)
	write(t, x.at("public/velho"), "x")
	if err := os.Symlink("public", x.at("atual")); err != nil {
		t.Fatal(err)
	}
	x.text(t, 0, "push", "a", "--yes", "--mirror")
	x.wantLink(t, "atual", "public")
	x = linksFx(t, obj{"Public_html": obj{"to": "public", "if_exists": "backup"}}, nil)
	write(t, x.at("public_html/index.html"), "velho")
	x.text(t, 0, "push", "a", "--yes", "--mirror")
	x.wantLink(t, "Public_html", "public")
	if x.read("public/index.html") != "novo" {
		t.Error("apagou através do link")
	}
	if runtime.GOOS == "windows" && x.read("Public_html.old/index.html") != "velho" {
		t.Error("a cópia perdeu o conteúdo")
	}
}

// O link que não abre não toma o lugar do que funcionava.
func TestSymlinkBrokenTargetRestores(t *testing.T) {
	for _, how := range []string{"backup", "replace"} {
		x := linksFx(t, obj{"web": obj{"to": "falta", "if_exists": how}}, nil)
		write(t, x.at("web/site.txt"), "no ar")
		out := x.text(t, 1, "push", "a", "--yes")
		if l, _ := filepath.Glob(x.at("web*")); x.read("web/site.txt") != "no ar" || len(l) != 1 || !strings.Contains(out, "falta") {
			t.Errorf("%s: %v %s", how, l, out)
		}
	}
	x := linksFx(t, obj{"atual": "releases/2"}, nil)
	write(t, x.at("releases/1/f"), "1")
	if err := os.Symlink(filepath.FromSlash("releases/1"), x.at("atual")); err != nil {
		t.Fatal(err)
	}
	x.text(t, 1, "push", "a", "--yes")
	x.wantLink(t, "atual", "releases/1")
	if x.read("atual/f") != "1" {
		t.Error("o link antigo não voltou")
	}
}

// public é um link para public_html no destino, e o config pede o contrário.
func TestSymlinkLoop(t *testing.T) {
	for _, mirror := range []bool{false, true} {
		x := linksFx(t, obj{"public_html": obj{"to": "public", "if_exists": "replace"}}, nil)
		write(t, x.at("public_html/index.html"), "no ar")
		if err := os.Symlink("public_html", x.at("public")); err != nil {
			t.Fatal(err)
		}
		if !mirror {
			x.text(t, 1, "push", "a", "--yes")
			if x.read("public_html/index.html") != "no ar" {
				t.Error("o site saiu do ar")
			}
			continue
		}
		if out := x.text(t, 0, "push", "a", "--yes", "--mirror"); x.read("public_html/index.html") != "no ar" || !strings.Contains(out, "próximo push") {
			t.Errorf("o site saiu do ar: %s", out)
		}
		x.text(t, 0, "push", "a", "--yes", "--mirror")
		x.wantLink(t, "public_html", "public")
		if x.read("public_html/index.html") != "novo" {
			t.Error("não convergiu")
		}
	}
}

// Origem vazia (build que falhou calado) não troca o site por um link.
func TestSymlinkReplaceNeedsAllowEmpty(t *testing.T) {
	x := linksFx(t, obj{"web": obj{"to": "public", "if_exists": "replace"}}, nil)
	os.RemoveAll(filepath.Join(x.root, "a", "public"))
	os.Remove(filepath.Join(x.root, "a", "a.txt"))
	write(t, x.at("web/site.txt"), "no ar")
	write(t, x.at("public/x"), "x")
	if out := x.text(t, 1, "push", "a", "--yes"); !strings.Contains(out, "--allow-empty") || x.read("web/site.txt") != "no ar" {
		t.Error(out)
	}
	x.text(t, 0, "push", "a", "--yes", "--allow-empty")
	x.wantLink(t, "web", "public")
}

// O link de que outro depende nasce antes; no Windows, criado antes do alvo, ele nunca abriria a pasta.
func TestSymlinkChain(t *testing.T) {
	x := linksFx(t, obj{"a1": "b1/sub", "b1": "c1", "c1": "public"}, nil)
	write(t, filepath.Join(x.root, "a", "public", "sub", "f"), "ok")
	if out := x.text(t, 0, "push", "a", "--yes"); x.read("a1/f") != "ok" || strings.Contains(out, "não existe no destino") {
		t.Error(out)
	}
	x = linksFx(t, obj{"cedo": "../c"}, nil)
	x.text(t, 0, "push", "a", "--yes")
	x.text(t, 0, "push", "c", "--yes")
	x.text(t, 0, "push", "a", "--yes")
	if l, err := os.ReadDir(x.at("cedo")); err != nil || len(l) != 1 {
		t.Error("o link criado antes do alvo não abre")
	}
	if out := x.text(t, 0, "push", "a", "--yes"); !strings.Contains(out, "Nada a fazer") {
		t.Error(out)
	}
}

func TestSymlinkBackupNameTakenByConfig(t *testing.T) {
	x := linksFx(t, obj{"w": obj{"to": "public", "if_exists": "backup"}, "w.old": "public"}, nil)
	write(t, x.at("w/f"), "velho")
	acts, _, _ := x.push(t, 0)
	if !slices.Equal(acts, []string{"w backup", "w.old create"}) || x.read("w.old-2/f") != "velho" {
		t.Error(acts)
	}
	x.wantLink(t, "w.old", "public")
}

func TestSymlinkBackslashTarget(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("só o destino local no Windows troca a barra")
	}
	x := linksFx(t, obj{"l": `public\sub`}, nil)
	write(t, filepath.Join(x.root, "a", "public", "sub", "f"), "f")
	x.reconf(t, `"targets":{"s":`, `"targets":{"loc":{"type":"local","path":`+js(t, x.dst)+`},"s":`)
	x.reconf(t, `"targets":["s"],"to":"a"`, `"targets":["loc"],"to":"a"`)
	x.push(t, 0)
	if acts, _, _ := x.push(t, 0); !slices.Equal(acts, []string{"l same"}) {
		t.Error(acts)
	}
}
