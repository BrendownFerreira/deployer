package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// linkDir cria um link de pasta que não exige privilégio: junction no Windows, symlink no resto.
func linkDir(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.FromSlash(link), filepath.FromSlash(target)).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v %s", err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// extFx é o setup com a origem numa pasta "build" separada do config.
func extFx(t *testing.T) (fx, string) {
	t.Helper()
	f := setup(t, func(cfg, _ map[string]any) { cfg["source"] = "../build" })
	build := filepath.Join(filepath.Dir(f.src), "build")
	write(t, filepath.Join(build, "index.html"), "v1")
	write(t, filepath.Join(build, "app.js"), "v1")
	return f, build
}

func names(t *testing.T, dir string) string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return strings.Join(out, " ")
}

func TestLinkedSourceKeepsSite(t *testing.T) {
	f, build := extFx(t)
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("1º push: %d %s", code, errs)
	}
	real := build + "-v2"
	if err := os.Rename(build, real); err != nil {
		t.Fatal(err)
	}
	linkDir(t, real, build)
	write(t, filepath.Join(real, "novo.txt"), "n")
	code, out, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg)
	if got := names(t, f.dst); code != 0 || got != "app.js index.html novo.txt" {
		t.Fatalf("código %d, site [%s]\n%s\n%s", code, got, out, errs)
	}
}

func TestSourceThatIsAFileFails(t *testing.T) {
	f := setup(t, func(cfg, _ map[string]any) { cfg["source"] = "a.txt" })
	if code, out, _ := run(t, false, "plan", "local", "-c", f.cfg); code != 1 {
		t.Fatalf("código %d\n%s", code, out)
	}
}

func TestLinkedLocalDestinationIsListed(t *testing.T) {
	f, build := extFx(t)
	real := filepath.Join(filepath.Dir(f.src), "disco")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir(t, real, f.dst)
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("1º push: %d %s", code, errs)
	}
	if err := os.Remove(filepath.Join(build, "app.js")); err != nil {
		t.Fatal(err)
	}
	_, out, _ := run(t, false, "plan", "local", "--json", "-c", f.cfg)
	m := jsonOf(t, out)
	if up, del := planList(t, m, "upload"), planList(t, m, "delete"); len(up) != 0 || strings.Join(del, " ") != "app.js" {
		t.Fatalf("upload %v delete %v", up, del)
	}
}

func TestEmptySourceNeedsAllowEmpty(t *testing.T) {
	f, build := extFx(t)
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("1º push: %d %s", code, errs)
	}
	for _, n := range []string{"index.html", "app.js"} {
		if err := os.Remove(filepath.Join(build, n)); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(build, "sub", "deployer-vazio", ".keep"), "")
	if err := os.Remove(filepath.Join(build, "sub", "deployer-vazio", ".keep")); err != nil { // só pastas também é vazio
		t.Fatal(err)
	}
	for _, extra := range [][]string{nil, {"--mirror"}, {"--json"}} {
		code, out, errs := run(t, false, append([]string{"push", "local", "--yes", "-c", f.cfg}, extra...)...)
		if got := names(t, f.dst); code != 1 || got != "app.js index.html" || !strings.Contains(out+errs, "--allow-empty") {
			t.Fatalf("%v: código %d, site [%s]\n%s\n%s", extra, code, got, out, errs)
		}
	}
	if code, _, errs := run(t, false, "plan", "local", "-c", f.cfg); code != 0 || !strings.Contains(errs, "--allow-empty") {
		t.Fatalf("plan: código %d, stderr: %s", code, errs)
	}
	code, _, errs := run(t, false, "push", "local", "--yes", "--allow-empty", "-c", f.cfg)
	if got := names(t, f.dst); code != 0 || strings.Contains(got, "index.html") {
		t.Fatalf("--allow-empty: código %d, site [%s] %s", code, got, errs)
	}
}

// Um segredo que é prefixo de outro não pode deixar o resto do maior à mostra.
func TestScrubPrefixSecret(t *testing.T) {
	for _, order := range [][]string{{"app", "app_S3nha"}, {"app_S3nha", "app"}} {
		a := &app{secrets: order}
		if got := a.scrub("user=app pass=app_S3nha"); got != "user=*** pass=***" {
			t.Errorf("%v: %q", order, got)
		}
	}
}

func TestValidateEscapesTargetName(t *testing.T) {
	f := setup(t, func(cfg, _ map[string]any) {
		cfg["targets"] = map[string]any{"a\x1b[31mX": map[string]any{"type": "sftp", "host": "h", "user": "u", "path": "/x"}}
	})
	if code, out, errs := run(t, false, "validate", "-c", f.cfg); code != 0 || strings.Contains(out, "\x1b") {
		t.Fatalf("código %d %q %s", code, out, errs)
	}
}

// path é um link para o projeto: o --mirror apagaria a própria origem.
func TestLinkedPathOverSourceIsRefused(t *testing.T) {
	f, build := extFx(t)
	linkDir(t, filepath.Dir(build), f.dst)
	code, out, errs := run(t, false, "push", "local", "--yes", "--mirror", "-c", f.cfg)
	if got := names(t, build); code != 2 || got != "app.js index.html" || !strings.Contains(errs, "se sobrepõem") {
		t.Fatalf("código %d, origem [%s]\n%s\n%s", code, got, out, errs)
	}
}

func TestMirrorKeepsStateBehindLink(t *testing.T) {
	f := setup(t, nil)
	real := filepath.ToSlash(filepath.Join(filepath.Dir(f.src), "disco"))
	write(t, filepath.Join(real, "estrangeiro.txt"), "x")
	linkDir(t, real, f.dst)
	f = reconf(t, f, func(tg map[string]any) { tg["state_dir"] = real + "/.st" })
	for range 2 {
		if code, _, errs := run(t, false, "push", "local", "--mirror", "--yes", "-c", f.cfg); code != 0 {
			t.Fatalf("código %d, stderr: %s", code, errs)
		}
		write(t, filepath.Join(f.src, "a.txt"), "outro conteúdo")
	}
	if mf, _ := filepath.Glob(filepath.Join(real, ".st", "*", "manifest-*.json")); len(mf) < 2 {
		t.Fatalf("histórico de manifestos apagado: %v", mf)
	}
	if got := names(t, real); got != ".st a.txt" {
		t.Fatalf("destino [%s]", got)
	}
}

// No 1º deploy o path ainda não existe: a contenção do estado sai da pasta existente mais próxima.
func TestFirstMirrorKeepsStateBehindLink(t *testing.T) {
	f := setup(t, nil)
	real := filepath.ToSlash(filepath.Join(filepath.Dir(f.src), "disco"))
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir(t, real, f.dst)
	f = reconf(t, f, func(tg map[string]any) { tg["path"], tg["state_dir"] = f.dst+"/novo/site", real+"/novo/site/.st" })
	code, out, errs := run(t, false, "push", "local", "--mirror", "--yes", "--json", "-c", f.cfg)
	if del := planList(t, jsonOf(t, out), "delete"); code != 0 || len(del) != 0 {
		t.Fatalf("código %d, delete %v %s", code, del, errs)
	}
}

// Uma pasta da origem que é um link no destino não recebe nada: sem o aviso, o push sairia com 0 e o destino velho.
func TestLinkedDestFolderIsWarned(t *testing.T) {
	const msg = "é um link no destino; nada abaixo dela será enviado (aponte o alvo para a pasta real, ou apague o link)"
	for name, state := range map[string]string{"estado fora": "", "estado abaixo do link": "/sub/estado"} {
		t.Run(name, func(t *testing.T) {
			f := setup(t, func(_, tg map[string]any) {
				if state != "" {
					tg["state_dir"] = tg["path"].(string) + state
				}
			})
			write(t, filepath.Join(f.src, "sub", "x", "keep.txt"), "v1")
			write(t, filepath.Join(f.src, "outra", "y.txt"), "v1")
			real := filepath.Join(t.TempDir(), "real")
			if err := os.MkdirAll(real, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(f.dst, 0o755); err != nil {
				t.Fatal(err)
			}
			linkDir(t, real, filepath.Join(filepath.FromSlash(f.dst), "sub"))
			for _, args := range [][]string{{"plan", "local"}, {"push", "local", "--yes"}, {"push", "local", "--yes"}} { // o último não tem o que enviar
				if code, _, errs := run(t, false, append(args, "-c", f.cfg)...); code != 0 || strings.Count(errs, "aviso: sub: "+msg) != 1 || strings.Count(errs, msg) != 1 {
					t.Errorf("%q: código %d, stderr: %s", args, code, errs)
				}
				code, out, _ := run(t, false, append(args, "--json", "-c", f.cfg)...)
				if w := fmt.Sprint(jsonOf(t, out)["warnings"]); code != 0 || strings.Count(w, "sub: "+msg) != 1 {
					t.Errorf("%q --json: código %d, warnings: %s", args, code, w)
				}
				if d := planList(t, jsonOf(t, out), "drift"); !slices.Equal(d, []string{"sub"}) {
					t.Errorf("%q --json: drift %q", args, d)
				}
			}
			if _, err := os.Stat(filepath.Join(real, "x")); !os.IsNotExist(err) {
				t.Errorf("gravou através do link: %v", err)
			}
		})
	}
}

// A lista de divergências diz "serão sobrescritos": a pasta barrada por um link não entra nela, e o arquivo
// trocado por um link entra, sem o aviso de que nada abaixo dele será enviado.
func TestLinkedDestInTextPlan(t *testing.T) {
	f := setup(t, nil)
	write(t, filepath.Join(f.src, "sub", "x.txt"), "v1")
	if err := os.MkdirAll(f.dst, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"sub", "a.txt"} {
		linkDir(t, t.TempDir(), filepath.Join(filepath.FromSlash(f.dst), n))
	}
	code, out, errs := run(t, false, "plan", "local", "-c", f.cfg)
	if code != 0 || strings.Count(errs, "nada abaixo") != 1 || !strings.Contains(errs, "aviso: sub: ") {
		t.Errorf("código %d, stderr: %s", code, errs)
	}
	wantAll(t, out, "divergências 1, estrangeiros 1,", "Divergências (alterados no destino, serão sobrescritos) (1):\n  ! a.txt\n",
		"use --mirror para apagar) (1):\n  ? sub\n")
}

// A pasta barrada pelo link existe também na origem: com --mirror ela ia para Delete, e o estado sumia do caminho.
func TestMirrorKeepsSourceFolderLinkAboveState(t *testing.T) {
	f := setup(t, func(_, tg map[string]any) { tg["state_dir"] = tg["path"].(string) + "/sub/st" })
	write(t, filepath.Join(f.src, "sub", "k.txt"), "k")
	if err := os.MkdirAll(f.dst, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(f.dst, "sub")
	linkDir(t, t.TempDir(), link)
	for _, args := range [][]string{{"push", "local", "--yes"}, {"push", "local", "--mirror", "--yes"}} {
		if code, out, errs := run(t, false, append(args, "-c", f.cfg)...); code != 0 {
			t.Fatalf("%v: código %d %s %s", args, code, out, errs)
		}
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("o link acima do estado sumiu: %v", err)
	}
	if code, out, _ := run(t, false, "plan", "local", "-c", f.cfg); code != 0 || strings.Contains(out, "primeiro deploy") {
		t.Fatalf("o estado se perdeu: código %d %s", code, out)
	}
}
