package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// O valor de uma ${VAR} pode ser segredo: o plano mostra a origem como está no config.
func TestSendAsPlanHidesVariableValue(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, _ map[string]any) { p["a"]["send_as"] = obj{"${DEP_T_ORIGEM}": ".env"} })
	write(t, filepath.Join(x.root, "a", "valor-oculto"), "X")
	t.Setenv("DEP_T_ORIGEM", "valor-oculto")
	code, out, errs := runHk(t, x.env, "plan", "a", "-c", x.cfg)
	if code != 0 || strings.Contains(out+errs, "valor-oculto") || !strings.Contains(out, "${DEP_T_ORIGEM} → .env") {
		t.Fatalf("%d %s %s", code, out, errs)
	}
}

// Sem a variável não há como saber que arquivo é o segredo do outro projeto, e ele subiria com o próprio nome.
func TestUnknownSecretOfOtherProjectStopsPush(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(p map[string]obj)
		want int
	}{
		"send_as na mesma pasta": {func(p map[string]obj) {
			p["a"]["path"], p["a"]["send_as"] = "../b", obj{"seg/${DEP_T_FALTA}.env": ".env"}
		}, 2},
		"começa pela variável": {func(p map[string]obj) {
			p["a"]["path"], p["a"]["send_as"] = "../b", obj{"${DEP_T_FALTA}.env": ".env"}
		}, 2},
		"noutra pasta": {func(p map[string]obj) { p["a"]["send_as"] = obj{"seg/${DEP_T_FALTA}.env": ".env"} }, 0},
	} {
		x := multiFx(t, func(p map[string]obj, _ map[string]any) { c.edit(p) })
		write(t, filepath.Join(x.root, "b", "seg", "prod.env"), "SEGREDO")
		code, _, errs := runHk(t, x.env, "push", "b", "--yes", "-c", x.cfg)
		if code != c.want || c.want == 2 && (x.has("") || !strings.Contains(errs, "DEP_T_FALTA") || !strings.Contains(errs, `projeto "a"`)) {
			t.Errorf("%s: %d %s", name, code, errs)
		}
	}
}

// key parte da pasta do comando, e key_file, da pasta do deployer.json: a busca pelo segredo segue a mesma regra.
func TestUnknownKeyOfOtherProjectStopsPush(t *testing.T) {
	for field, want := range map[string]int{"key": 2, "key_file": 0} {
		x := multiFx(t, func(p map[string]obj, targets map[string]any) {
			o := obj{"type": "sftp", "host": "o", "user": "u", "path": "/o", field: "seg/${DEP_T_FALTA}"}
			targets["o"], p["a"]["targets"] = o, []string{"o"}
		})
		t.Chdir(filepath.Join(x.root, "b"))
		if code, _, errs := runHk(t, x.env, "push", "b", "--yes", "-c", x.cfg); code != want {
			t.Errorf("%s: %d %s", field, code, errs)
		}
	}
}

// O alvo que nenhum projeto usa também tem chave.
func TestUnknownKeyOfUnusedTargetStopsPush(t *testing.T) {
	x := multiFx(t, func(_ map[string]obj, targets map[string]any) {
		targets["o"] = obj{"type": "sftp", "host": "o", "user": "u", "path": "/o", "key_file": "../b/seg/${DEP_T_FALTA}.pem"}
	})
	write(t, filepath.Join(x.root, "b", "seg", "prod.pem"), "CHAVE")
	code, _, errs := runHk(t, x.env, "push", "b", "--yes", "-c", x.cfg)
	if code != 2 || x.has("") || !strings.Contains(errs, "DEP_T_FALTA") || !strings.Contains(errs, `"o"`) {
		t.Errorf("%d %s", code, errs)
	}
}

func fileList(t *testing.T, p map[string]any, key, a, b string) (out []string) {
	t.Helper()
	l, ok := p["plan"].(map[string]any)[key].([]any)
	if !ok {
		t.Fatalf("plan sem %s", key)
	}
	for _, v := range l {
		m := v.(map[string]any)
		s := m[a].(string) + " " + m[b].(string)
		out = append(out, s)
	}
	return out
}

func TestSendAsKeep(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, _ map[string]any) {
		p["a"]["send_as"] = obj{".env.exemplo": obj{"to": "conf/.env", "if_exists": "keep"}}
	})
	src, dst := filepath.Join(x.root, "a", ".env.exemplo"), filepath.Join(filepath.FromSlash(x.dst), "a", "conf", ".env")
	push := func(action, want string, args ...string) {
		t.Helper()
		code, out, errs := runHk(t, x.env, append([]string{"push", "a", "--yes", "--json", "-c", x.cfg}, args...)...)
		if code != 0 {
			t.Fatalf("%d %s", code, errs)
		}
		_, m := projs(t, out)
		if got := fileList(t, m[0], "files", "path", "action"); !slices.Equal(got, []string{"conf/.env " + action}) {
			t.Errorf("files %v, queria %s", got, action)
		}
		if f := planList(t, m[0], "foreign"); len(f) != 0 {
			t.Errorf("estrangeiros %v", f)
		}
		if b, _ := os.ReadFile(dst); string(b) != want {
			t.Errorf("no destino %q, queria %q", b, want)
		}
	}
	write(t, src, "V1")
	push("upload", "V1")
	write(t, src, "V2 maior")
	push("same", "V1")
	write(t, dst, "do servidor")
	push("same", "do servidor", "--mirror")
	os.Remove(dst)
	push("upload", "V2 maior")
	if x.has("a/.env.exemplo") {
		t.Error("a origem subiu com o próprio nome")
	}
}

// Pasta excluída ou que a origem não tem é criada; repetir não muda nada; --mirror e sair do config não a apagam.
func TestFolders(t *testing.T) {
	folders := any(obj{"storage/app": "2775", "vazia": obj{"mode": "0700", "if_exists": "keep"}})
	x := multiFx(t, func(p map[string]obj, _ map[string]any) {
		p["a"]["folders"], p["a"]["exclude"] = folders, []string{"/storage/"}
	})
	write(t, filepath.Join(x.root, "a", "storage", "local.txt"), "x")
	push := func(want ...string) {
		t.Helper()
		code, out, errs := runHk(t, x.env, "push", "a", "--mirror", "--yes", "--json", "-c", x.cfg)
		if code != 0 {
			t.Fatalf("%d %s", code, errs)
		}
		_, m := projs(t, out)
		if got := fileList(t, m[0], "folders", "path", "action"); !slices.Equal(got, want) {
			t.Errorf("folders %v, queria %v", got, want)
		}
		if !x.has("a/storage/app") || !x.has("a/vazia") || x.has("a/storage/local.txt") {
			t.Error("pasta não criada, ou o excluído subiu")
		}
	}
	push("storage/app create", "vazia create")
	mode := func(p string) os.FileMode {
		fi, err := os.Stat(filepath.Join(filepath.FromSlash(x.dst), "a", p))
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode() & (os.ModePerm | os.ModeSetgid)
	}
	push("storage/app same", "vazia same")
	if runtime.GOOS != "windows" {
		if mode("storage/app") != 0o775|os.ModeSetgid || mode("vazia") != 0o700 {
			t.Errorf("modos %v %v", mode("storage/app"), mode("vazia"))
		}
		for _, d := range []string{"storage/app", "vazia"} {
			os.Chmod(filepath.Join(filepath.FromSlash(x.dst), "a", d), 0o755)
		}
		push("storage/app chmod", "vazia same")
		if mode("storage/app") != 0o775|os.ModeSetgid || mode("vazia") != 0o755 {
			t.Errorf("modos %v %v", mode("storage/app"), mode("vazia"))
		}
	}
	write(t, filepath.Join(filepath.FromSlash(x.dst), "a", "storage", "app", "envio.txt"), "do site")
	push("storage/app same", "vazia same")
	if !x.has("a/storage/app/envio.txt") {
		t.Error("mexeu no conteúdo")
	}

	b, _ := os.ReadFile(x.cfg)
	write(t, x.cfg, strings.Replace(string(b), js(t, folders), "{}", 1))
	trustCfg(t, x.cfg)
	if code, out, errs := runHk(t, x.env, "push", "a", "--mirror", "--yes", "-c", x.cfg); code != 0 || !x.has("a/storage/app") || !x.has("a/vazia") {
		t.Errorf("a pasta saiu do config e foi apagada: %d %s %s", code, out, errs)
	}
}

func TestFolderInTheWay(t *testing.T) {
	x := multiFx(t, func(p map[string]obj, _ map[string]any) { p["a"]["folders"] = obj{"x/y": "0755"} })
	write(t, filepath.Join(filepath.FromSlash(x.dst), "a", "x"), "arquivo")
	if code, _, errs := runHk(t, x.env, "push", "a", "--yes", "-c", x.cfg); code != 1 || !strings.Contains(errs, `"x"`) || !strings.Contains(errs, "folders") || x.has("a/a.txt") {
		t.Errorf("arquivo no destino: %d %s", code, errs)
	}
	os.Remove(filepath.Join(filepath.FromSlash(x.dst), "a", "x"))
	write(t, filepath.Join(x.root, "a", "x"), "arquivo")
	if code, _, errs := runHk(t, x.env, "push", "a", "--yes", "-c", x.cfg); code != 2 || !strings.Contains(errs, "folders") || x.has("a/a.txt") {
		t.Errorf("arquivo na origem: %d %s", code, errs)
	}
}
