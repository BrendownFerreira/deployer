package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/match"
)

var examplesDir = filepath.Join("..", "..", "docs", "examples")

func exampleFiles(t *testing.T) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(examplesDir, "*.json"))
	if len(files) != 6 {
		t.Fatalf("exemplos: %q", files)
	}
	return append(files, "example.json")
}

// excluded é o exclude que vale para o envio: o da raiz e o do projeto.
func excluded(t *testing.T, j config.Job) *match.Matcher {
	t.Helper()
	m, err := match.New(slices.Concat(j.Config.Exclude, j.Target.Exclude))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// O exemplo de Laravel e o do init não podem levar dados desta máquina por cima dos do servidor.
func TestLaravelExamplesKeepServerData(t *testing.T) {
	var first []string
	for _, f := range []string{"example.json", filepath.Join(examplesDir, "laravel.json"), filepath.Join(examplesDir, "laravel-shared-hosting.json")} {
		c, err := config.Load(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, j := range c.Jobs() {
			m := excluded(t, j)
			for _, p := range []string{".env", ".env.production", "auth.json", "database/database.sqlite", "database/database.sqlite-wal", "storage/oauth-private.key",
				"storage/app/private/x.pdf", "storage/app/public/x.jpg", "storage/logs/laravel.log", "storage/framework/sessions/x",
				"bootstrap/cache/config.php", "public/hot"} {
				if !m.Excluded(p, false) {
					t.Errorf("%s envia %s", f, p)
				}
			}
			for _, p := range []string{"artisan", "database/migrations/x.php", "public/index.php", "bootstrap/app.php"} {
				if m.Excluded(p, false) {
					t.Errorf("%s deixa de enviar %s", f, p)
				}
			}
		}
		if first == nil {
			first = c.Exclude
		} else if len(c.Exclude) < len(first) || !slices.Equal(first, c.Exclude[:len(first)]) || (strings.HasSuffix(f, "laravel.json") && len(first) != len(c.Exclude)) {
			t.Errorf("exclude diferente entre os exemplos: %q e %q", first, c.Exclude)
		}
	}
}

// Os modelos usam projects e trazem o concurrency à vista; os de docs, o env_file. Todos passam no validate
// com as variáveis deles no env_file.
func TestExamplesUseProjectsAndValidate(t *testing.T) {
	env := "DEPLOY_PROD_HOST=h\nDEPLOY_PROD_PORT=22\nDEPLOY_PROD_USER=u\nDEPLOY_PROD_PATH=/p\nDEPLOY_PROD_KEY=k\nDEPLOY_SSH_HOST=h\nSECRETS_DIR=s\n" +
		"DEPLOY_HOST=h\nDEPLOY_PORT=22\nDEPLOY_USER=u\nDEPLOY_PATH=/p\nVPS_HOST=v\n"
	for _, f := range exampleFiles(t) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var c struct {
			EnvFile  string `json:"env_file"`
			Projects map[string]any
			Targets  map[string]map[string]any
		}
		if err := json.Unmarshal(b, &c); err != nil || len(c.Projects) == 0 {
			t.Errorf("%s: sem projects, %v", f, err)
		}
		if f != "example.json" && c.EnvFile != ".env" {
			t.Errorf("%s: env_file %q", f, c.EnvFile)
		}
		dir := t.TempDir()
		cfg := filepath.Join(dir, "site", "deployer.json")
		write(t, cfg, string(b))
		if f != "example.json" {
			write(t, filepath.Join(dir, "site", ".env"), env)
			write(t, filepath.Join(dir, "site", ".env.test"), "DEPLOY_PATH=/test\n")
		}
		for n, tg := range c.Targets {
			if tg["type"] == "sftp" && tg["concurrency"] == nil {
				t.Errorf("%s: alvo %s sem concurrency", f, n)
			}
			if code, _, errs := run(t, false, "validate", "--target", n, "-c", cfg); code != 0 {
				t.Errorf("%s --target %s: %d %s", f, n, code, errs)
			}
		}
	}
}

// O config do init passa no validate sem variável nenhuma, sem env_file, sem comando e sem pedir confiança.
func TestInitValidatesWithoutVariables(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "deployer.json")
	if code, _, errs := run(t, false, "init", "-c", cfg); code != 0 {
		t.Fatalf("init: %d %s", code, errs)
	}
	for _, args := range [][]string{{"validate", "-c", cfg}, {"validate", "--target", "prod", "-c", cfg}} {
		if code, _, errs := run(t, false, args...); code != 0 {
			t.Errorf("%v: %d %s", args, code, errs)
		}
	}
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"${", "env_file", "_env\"", "password", "passphrase", "hooks"} {
		if strings.Contains(string(b), s) {
			t.Errorf("o config do init tem %q", s)
		}
	}
}

// Em hospedagem compartilhada com SSH, o composer roda lá e public_html é um link: os dois ficam fora do envio,
// os comandos podem rodar em todo push e nada do que já existia é apagado.
func TestSharedHostingExample(t *testing.T) {
	file := filepath.Join(examplesDir, "laravel-shared-hosting.json")
	c, err := config.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	j := c.Jobs()[0]
	m := excluded(t, j)
	for _, p := range []string{"vendor/autoload.php", "public_html", "public_html.old", "public/storage"} {
		if !m.Excluded(p, false) {
			t.Errorf("envia %s", p)
		}
	}
	for _, p := range []string{"composer.json", "composer.lock", "public/build/manifest.json", "resources/views/app.blade.php"} {
		if m.Excluded(p, false) {
			t.Errorf("deixa de enviar %s", p)
		}
	}
	after := j.Target.Hooks.Remote.After
	index := func(s string) int {
		return slices.IndexFunc(after, func(h string) bool { return strings.Contains(h, s) })
	}
	if c, mi, ca := index("composer"), index("artisan migrate"), index("config:cache"); c != 0 || c > mi || mi > ca {
		t.Errorf("ordem: composer %d, migrate %d, cache %d", c, mi, ca)
	}

	// o mesmo exemplo num destino local, sem os comandos, três vezes
	tmp := t.TempDir()
	for _, k := range []string{"LOCALAPPDATA", "XDG_STATE_HOME", "XDG_CACHE_HOME", "HOME", "USERPROFILE"} {
		t.Setenv(k, tmp)
	}
	if err := os.Symlink("x", filepath.Join(tmp, "probe")); err != nil {
		t.Skip("este usuário não cria links")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(tmp, "dst")
	doc["targets"] = map[string]any{"prod": map[string]any{"type": "local", "path": filepath.ToSlash(dst)}}
	delete(doc["projects"].(map[string]any)["site"].(map[string]any), "hooks")
	b, err = json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(tmp, "src")
	cfg := filepath.Join(src, "deployer.json")
	write(t, cfg, string(b))
	write(t, filepath.Join(src, ".env.production"), "APP_ENV=production")
	write(t, filepath.Join(src, "public", "index.php"), "novo")
	write(t, filepath.Join(src, "storage", "app", "public", "local.jpg"), "daqui")
	write(t, filepath.Join(dst, "public_html", "index.php"), "site antigo")
	write(t, filepath.Join(dst, "storage", "app", "public", "x.jpg"), "x")
	if code, _, errs := run(t, false, "trust", "-c", cfg); code != 0 {
		t.Fatalf("trust: %d %s", code, errs)
	}
	for range 3 {
		if code, out, errs := run(t, false, "push", "-y", "-c", cfg); code != 0 {
			t.Fatalf("push: %d %s %s", code, out, errs)
		}
	}
	for p, want := range map[string]string{".env": "APP_ENV=production", "public_html/index.php": "novo", "public_html.old/index.php": "site antigo", "public_html/storage/x.jpg": "x"} {
		if b, err := os.ReadFile(filepath.Join(dst, p)); string(b) != want {
			t.Errorf("%s: %q, %v", p, b, err)
		}
	}
	if es, _ := os.ReadDir(filepath.Join(dst, "storage", "app", "public")); len(es) != 1 {
		t.Errorf("o que veio desta máquina ou um link sobrou em storage/app/public: %v", es)
	}
}

// Nenhum exemplo envia o .env desta máquina com o próprio nome.
func TestExamplesKeepLocalEnv(t *testing.T) {
	for _, f := range exampleFiles(t) {
		c, err := config.Load(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, j := range c.Jobs() {
			m := excluded(t, j)
			for _, p := range []string{".env", ".env.production"} {
				if !m.Excluded(p, false) {
					t.Errorf("%s: %s → %s envia %s", f, j.Config.Project, j.Target.Name, p)
				}
			}
		}
	}
}
