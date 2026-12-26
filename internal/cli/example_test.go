package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/match"
)

// O exemplo de Laravel e o do init não podem levar dados desta máquina por cima dos do servidor.
func TestLaravelExamplesKeepServerData(t *testing.T) {
	var first []string
	for _, f := range []string{"example.json", filepath.Join("..", "..", "docs", "examples", "laravel.json"),
		filepath.Join("..", "..", "docs", "examples", "laravel-shared-hosting.json")} {
		c, err := config.Load(f)
		if err != nil {
			t.Fatal(err)
		}
		m, err := match.New(c.Exclude)
		if err != nil {
			t.Fatal(err)
		}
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
		if first == nil {
			first = c.Exclude
		} else if !slices.Equal(first, c.Exclude[:len(first)]) || (strings.HasSuffix(f, "laravel.json") && len(first) != len(c.Exclude)) {
			t.Errorf("exclude diferente entre os exemplos: %q e %q", first, c.Exclude)
		}
	}
}

// Os modelos trazem o env_file e o concurrency à vista, e o prod do init funciona só com o .env preenchido.
func TestExamplesUseEnvFileAndConcurrency(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("..", "..", "docs", "examples", "*.json"))
	if len(files) < 4 {
		t.Fatalf("exemplos: %q", files)
	}
	for _, f := range append(files, "example.json") {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var c struct {
			EnvFile string `json:"env_file"`
			Targets map[string]map[string]any
		}
		if err := json.Unmarshal(b, &c); err != nil || c.EnvFile != ".env" {
			t.Errorf("%s: env_file %q, %v", f, c.EnvFile, err)
		}
		for n, tg := range c.Targets {
			if tg["type"] == "sftp" && tg["concurrency"] == nil {
				t.Errorf("%s: alvo %s sem concurrency", f, n)
			}
		}
	}
	dir := t.TempDir()
	cfg := filepath.Join(dir, "deployer.json")
	write(t, cfg, string(exampleJSON))
	if code, _, errs := run(t, false, "validate", "--target", "prod", "-c", cfg); code != 2 || !strings.Contains(errs, `o env_file ".env" não existe`) {
		t.Errorf("sem .env: %d %s", code, errs)
	}
	write(t, filepath.Join(dir, ".env"), "APP_KEY=x\nDEPLOY_PROD_HOST=h\nDEPLOY_PROD_USER=u\nDEPLOY_PROD_PATH=/p\n")
	if code, _, errs := run(t, false, "validate", "--target", "prod", "-c", cfg); code != 0 {
		t.Errorf("com .env: %d %s", code, errs)
	}
}

// Em hospedagem compartilhada com SSH, o composer roda lá e public_html é um link: os dois ficam fora do envio,
// os comandos podem rodar em todo push e nada do que já existia é apagado.
func TestSharedHostingExample(t *testing.T) {
	c, err := config.Load(filepath.Join("..", "..", "docs", "examples", "laravel-shared-hosting.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := match.New(c.Exclude)
	if err != nil {
		t.Fatal(err)
	}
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
	after := c.Targets["prod"].Hooks.Remote.After
	index := func(s string) int {
		return slices.IndexFunc(after, func(h string) bool { return strings.Contains(h, s) })
	}
	if c, mi, ca := index("composer"), index("artisan migrate"), index("config:cache"); c < 0 || c > mi || mi > ca {
		t.Errorf("ordem: composer %d, migrate %d, cache %d", c, mi, ca)
	}
	if runtime.GOOS == "windows" {
		t.Skip("os links dependem do ln do Linux")
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, "public", "index.php"), "novo")
	write(t, filepath.Join(dir, "public_html", "index.php"), "site antigo")
	write(t, filepath.Join(dir, "storage", "app", "public", "x.jpg"), "x")
	for range 3 {
		for _, h := range after[:index("composer")] {
			cmd := exec.Command("sh", "-c", h)
			cmd.Dir = dir
			if o, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%s", h, err, o)
			}
		}
	}
	for p, want := range map[string]string{"public_html/index.php": "novo", "public_html.old/index.php": "site antigo", "public_html/storage/x.jpg": "x"} {
		if b, err := os.ReadFile(filepath.Join(dir, p)); string(b) != want {
			t.Errorf("%s: %q, %v", p, b, err)
		}
	}
	if es, _ := os.ReadDir(filepath.Join(dir, "storage", "app", "public")); len(es) != 1 {
		t.Errorf("sobrou link em storage/app/public: %v", es)
	}
}
