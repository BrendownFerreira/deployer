package cli

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/match"
)

// O exemplo de Laravel e o do init não podem levar dados desta máquina por cima dos do servidor.
func TestLaravelExamplesKeepServerData(t *testing.T) {
	var first []string
	for _, f := range []string{"example.json", filepath.Join("..", "..", "docs", "examples", "laravel.json")} {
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
		} else if !slices.Equal(first, c.Exclude) {
			t.Errorf("exclude diferente entre os exemplos: %q e %q", first, c.Exclude)
		}
	}
}
