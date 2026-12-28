package cli

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/transport/local"
)

// linksFx é o multiFx com os symlinks dados no projeto a, que tem public/index.html.
func linksFx(t *testing.T, links obj, edit func(p map[string]obj, targets map[string]any)) *multi {
	t.Helper()
	if err := os.Symlink("x", filepath.Join(t.TempDir(), "l")); err != nil {
		t.Skipf("sem permissão para criar links: %v", err)
	}
	x := multiFx(t, func(p map[string]obj, targets map[string]any) {
		p["a"]["symlinks"] = links
		if edit != nil {
			edit(p, targets)
		}
	})
	write(t, filepath.Join(x.root, "a", "public", "index.html"), "novo")
	return x
}

func (x *multi) at(p string) string { return filepath.Join(filepath.FromSlash(x.dst), "a", p) }

// link faz um push do projeto a e devolve "ação" de cada link do plano.
func (x *multi) push(t *testing.T, want int, args ...string) (actions []string, plan map[string]any, errs string) {
	t.Helper()
	code, out, errs := runHk(t, x.env, append([]string{"push", "a", "--yes", "--json", "-c", x.cfg}, args...)...)
	if code != want {
		t.Fatalf("saída %d, queria %d: %s", code, want, errs)
	}
	_, m := projs(t, out)
	if m[0]["plan"] == nil {
		return nil, nil, errs
	}
	return fileList(t, m[0], "symlinks", "path", "action"), m[0]["plan"].(map[string]any), errs
}

func (x *multi) wantLink(t *testing.T, p, to string) {
	t.Helper()
	if got, err := os.Readlink(x.at(p)); err != nil || filepath.ToSlash(got) != to {
		t.Errorf("%s aponta para %q (%v), queria %q", p, got, err, to)
	}
}

func TestSymlinkCreateRepeatFix(t *testing.T) {
	x := linksFx(t, obj{"public_html": "public", "sub/atual": "../public"}, nil)
	acts, _, _ := x.push(t, 0)
	if !slices.Equal(acts, []string{"public_html create", "sub/atual create"}) {
		t.Fatal(acts)
	}
	x.wantLink(t, "public_html", "public")
	x.wantLink(t, "sub/atual", "../public")
	if !x.has("a/public_html/index.html") || !x.has("a/sub/atual/index.html") {
		t.Error("o link não leva à pasta")
	}
	for range 2 {
		acts, p, _ := x.push(t, 0, "--mirror")
		if !slices.Equal(acts, []string{"public_html same", "sub/atual same"}) || len(p["delete"].([]any))+len(p["foreign"].([]any))+len(p["drift"].([]any))+len(p["mkdir"].([]any)) != 0 {
			t.Fatalf("%v %v", acts, p)
		}
	}
	if _, out, _ := runHk(t, x.env, "plan", "a", "-c", x.cfg); !strings.Contains(out, "Nada a fazer") || !strings.Contains(out, "= public_html → public") {
		t.Error(out)
	}
	os.Remove(x.at("public_html"))
	if err := os.Symlink("outra", x.at("public_html")); err != nil {
		t.Fatal(err)
	}
	if acts, _, _ := x.push(t, 0); !slices.Equal(acts, []string{"public_html update", "sub/atual same"}) {
		t.Error(acts)
	}
	x.wantLink(t, "public_html", "public")
	l, _ := filepath.Glob(x.at("*.deployer-tmp"))
	if len(l) != 0 {
		t.Errorf("sobrou %v", l)
	}
}

func TestSymlinkOverRealFolder(t *testing.T) {
	for _, c := range []struct {
		ifExists, action string
		code             int
	}{{"", "", 1}, {"keep", "keep", 0}, {"backup", "backup", 0}, {"replace", "replace", 0}} {
		link := any("public")
		if c.ifExists != "" {
			link = obj{"to": "public", "if_exists": c.ifExists}
		}
		x := linksFx(t, obj{"public_html": link}, nil)
		write(t, x.at("public_html/site/velho.txt"), "velho")
		write(t, x.at("public_html.old"), "ocupado")
		fora := filepath.Join(x.root, "fora")
		write(t, filepath.Join(fora, "intocado.txt"), "x")
		if err := os.Symlink(fora, x.at("public_html/storage")); err != nil {
			t.Fatal(err)
		}
		if c.ifExists == "replace" {
			if _, out, _ := runHk(t, x.env, "plan", "a", "-c", x.cfg); !strings.Contains(out, "public_html → public (APAGA a pasta que está lá, com 3 itens)") {
				t.Error(out)
			}
		}
		acts, p, errs := x.push(t, c.code)
		if c.code == 1 {
			if !strings.Contains(errs, "if_exists") || x.has("a/a.txt") || !x.has("a/public_html/site/velho.txt") {
				t.Errorf("sem if_exists: %s", errs)
			}
			continue
		}
		if !slices.Equal(acts, []string{"public_html " + c.action}) {
			t.Errorf("%s: %v", c.ifExists, acts)
		}
		one := p["symlinks"].([]any)[0].(map[string]any)
		switch c.ifExists {
		case "keep":
			if !x.has("a/public_html/site/velho.txt") {
				t.Error("keep mexeu na pasta")
			}
		case "backup":
			x.wantLink(t, "public_html", "public")
			x.push(t, 0, "--mirror", "--force-delete") // a cópia não é lixo do destino
			if one["backup"] != "public_html.old-2" || !x.has("a/public_html.old-2/site/velho.txt") || !x.has("a/public_html.old") {
				t.Errorf("backup %v", one)
			}
		case "replace":
			x.wantLink(t, "public_html", "public")
			l, _ := filepath.Glob(x.at("public_html*"))
			if one["items"] != 3.0 || len(l) != 2 {
				t.Errorf("replace %v, sobrou %v", one, l)
			}
		}
		if _, err := os.Stat(filepath.Join(fora, "intocado.txt")); err != nil {
			t.Errorf("%s: seguiu um link ao apagar", c.ifExists)
		}
	}
}

// Trocar a pasta do site por um link com o envio pela metade publicaria um site quebrado.
func TestSymlinkWaitsForUpload(t *testing.T) {
	x := linksFx(t, obj{"public_html": obj{"to": "public", "if_exists": "replace"}}, nil)
	write(t, x.at("public_html/velho.txt"), "velho")
	x.fk.failPath = "index.html"
	x.push(t, 1)
	if !x.has("a/public_html/velho.txt") {
		t.Error("trocou com falha no envio")
	}
}

// Se o servidor recusa o link depois de a pasta sair do lugar, ela volta.
func TestSymlinkRefusedRestoresFolder(t *testing.T) {
	x := linksFx(t, obj{"public_html": obj{"to": "public", "if_exists": "replace"}}, nil)
	write(t, x.at("public_html/velho.txt"), "velho")
	x.fk.failLink = true
	_, _, errs := x.push(t, 1)
	l, _ := filepath.Glob(x.at("public_html*"))
	if !x.has("a/public_html/velho.txt") || len(l) != 1 || !strings.Contains(errs, "public_html") {
		t.Errorf("%v %s", l, errs)
	}
}

// O histórico e o destino de outro projeto não podem ir embora com a pasta trocada.
func TestSymlinkRefusesWhatHoldsMore(t *testing.T) {
	link := obj{"web": obj{"to": "public", "if_exists": "replace"}}
	x := linksFx(t, link, func(p map[string]obj, targets map[string]any) {
		s := targets["s"].(map[string]any)
		s["state_dir"] = s["path"].(string) + "/a/web/estado"
	})
	if code, _, errs := runHk(t, x.env, "push", "a", "--yes", "-c", x.cfg); code != 2 || !strings.Contains(errs, "state_dir") {
		t.Errorf("estado: %d %s", code, errs)
	}
	for _, to := range []string{"a/web", "a/web/x"} {
		x = linksFx(t, link, func(p map[string]obj, _ map[string]any) {
			p["c"]["to"], p["a"]["exclude"] = to, []string{"/web/"}
		})
		if code, _, errs := runHk(t, x.env, "validate", "-c", x.cfg); code != 2 || !strings.Contains(errs, "symlinks") {
			t.Errorf("%s: %d %s", to, code, errs)
		}
	}
}

// O que a origem tem no caminho do link não sobe: gravaria através dele.
func TestSymlinkPathStaysOutOfUpload(t *testing.T) {
	x := linksFx(t, obj{"public_html": "public"}, nil)
	write(t, filepath.Join(x.root, "a", "public_html", "local.txt"), "x")
	x.push(t, 0)
	x.push(t, 0)
	x.wantLink(t, "public_html", "public")
	if x.has("a/public/local.txt") {
		t.Error("subiu através do link")
	}
}

// Com o link recusado, a pasta que ele deixaria de usar ainda está no ar: não pode ser apagada.
func TestSymlinkFailurePostponesDeletes(t *testing.T) {
	x := linksFx(t, obj{"atual": "public"}, nil)
	velho := filepath.Join(x.root, "a", "velho", "v.txt")
	write(t, velho, "v")
	if err := os.MkdirAll(x.at(""), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("velho", x.at("atual")); err != nil {
		t.Fatal(err)
	}
	x.fk.failLink = true
	x.push(t, 1)
	os.RemoveAll(filepath.Dir(velho))
	x.push(t, 1)
	if !x.has("a/atual/v.txt") {
		t.Error("apagou a pasta que o link ainda usa")
	}
	x.fk.failLink = false
	x.push(t, 0)
	x.wantLink(t, "atual", "public")
	if x.has("a/velho") {
		t.Error("a exclusão adiada não foi feita")
	}
}

func TestSymlinkBelowRemoteLink(t *testing.T) {
	x := linksFx(t, obj{"sub/l": "public"}, nil)
	write(t, filepath.Join(x.root, "a", "sub", "f.txt"), "f")
	fora := filepath.Join(x.root, "fora")
	write(t, filepath.Join(fora, "x"), "x")
	os.MkdirAll(x.at(""), 0o755)
	if err := os.Symlink(fora, x.at("sub")); err != nil {
		t.Fatal(err)
	}
	if _, _, errs := x.push(t, 1); !strings.Contains(errs, `"sub"`) || x.has("a/a.txt") {
		t.Error(errs)
	}
	if _, err := os.Lstat(filepath.Join(fora, "l")); err == nil {
		t.Error("criou o link fora do destino")
	}
}

// Um nome parecido com o da cópia, mas enviado pelo projeto, segue as regras de sempre.
func TestSymlinkBackupNameSentByProject(t *testing.T) {
	x := linksFx(t, obj{"web": obj{"to": "public", "if_exists": "backup"}}, nil)
	mine := filepath.Join(x.root, "a", "web.old", "m.txt")
	write(t, mine, "m")
	x.push(t, 0)
	if _, p, _ := x.push(t, 0); len(p["upload"].([]any)) != 0 {
		t.Errorf("reenviou %v", p["upload"])
	}
	os.RemoveAll(filepath.Dir(mine))
	x.push(t, 0)
	if x.has("a/web.old") {
		t.Error("não apagou o que saiu da origem")
	}
}

// Sem saber onde o histórico fica, trocar uma pasta de verdade poderia levá-lo junto.
func TestSymlinkUndecidedState(t *testing.T) {
	dst := t.TempDir()
	write(t, filepath.Join(dst, "web", "x"), "x")
	for how, want := range map[string]bool{"keep": false, "backup": true, "replace": true} {
		d := &deploy{ctx: t.Context(), t: local.New(1), tg: &config.Target{Path: filepath.ToSlash(dst)},
			cfg: &config.Config{Symlinks: map[string]config.Link{"web": {To: "public", IfExists: how}}}}
		if _, err := d.planLinks(stateGuard{}, true); errors.Is(err, config.ErrConfig) != want {
			t.Errorf("%s: %v", how, err)
		}
	}
}

// Alvo absoluto em destino local: no Windows "C:/..." não passa em path.IsAbs, e era lido como relativo ao link.
func TestSymlinkAbsoluteTargetOnLocal(t *testing.T) {
	// local com os symlinks dados, cada "to" a partir da pasta a do destino, escrito absoluto
	local := func(t *testing.T, links map[string]string) *multi {
		var x *multi
		x = linksFx(t, obj{}, func(p map[string]obj, targets map[string]any) {
			s := targets["s"].(map[string]any)
			s["type"] = "local"
			delete(s, "host")
			delete(s, "user")
			l := obj{}
			for k, to := range links {
				l[k] = obj{"to": s["path"].(string) + "/a/" + to, "if_exists": "replace"}
			}
			p["a"]["symlinks"] = l
		})
		return x
	}
	opens := func(t *testing.T, x *multi, p, file string) {
		t.Helper()
		if _, err := os.ReadDir(x.at(p)); err != nil || !x.has("a/"+p+"/"+file) {
			t.Errorf("%s não abre: %v", p, err)
		}
	}
	t.Run("o --mirror adia o link", func(t *testing.T) {
		x := local(t, map[string]string{"public_html": "public"})
		write(t, x.at("public_html/index.html"), "no ar")
		if err := os.Symlink("public_html", x.at("public")); err != nil {
			t.Fatal(err)
		}
		if out := x.text(t, 0, "push", "a", "--yes", "--mirror"); x.read("public_html/index.html") != "no ar" || !strings.Contains(out, "próximo push") {
			t.Errorf("o site saiu do ar: %s", out)
		}
		x.text(t, 0, "push", "a", "--yes", "--mirror")
		if x.read("public_html/index.html") != "novo" {
			t.Error("não convergiu")
		}
	})
	if runtime.GOOS == "windows" {
		t.Run("a caixa do alvo não importa no Windows", func(t *testing.T) {
			x := local(t, map[string]string{"public_html": "PUBLIC"})
			write(t, x.at("public_html/index.html"), "no ar")
			if err := os.Symlink("public_html", x.at("public")); err != nil {
				t.Fatal(err)
			}
			if out := x.text(t, 0, "push", "a", "--yes", "--mirror"); !strings.Contains(out, "próximo push") {
				t.Errorf("não adiou: %s", out)
			}
		})
	}
	t.Run("refaz o link criado antes do alvo", func(t *testing.T) {
		x := local(t, map[string]string{"atual": "rel"})
		x.text(t, 0, "push", "a", "--yes")
		write(t, filepath.Join(x.root, "a", "rel", "x.txt"), "x")
		x.text(t, 0, "push", "a", "--yes")
		x.text(t, 0, "push", "a", "--yes")
		opens(t, x, "atual", "x.txt")
	})
	t.Run("cria antes o link por onde o outro passa", func(t *testing.T) {
		x := local(t, map[string]string{"atual": "zz", "zz": "public"})
		x.text(t, 0, "push", "a", "--yes")
		opens(t, x, "atual", "index.html")
	})
}
