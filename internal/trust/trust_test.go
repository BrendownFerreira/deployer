package trust

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/config"
)

// load grava body em <tmp>/<sub>/deployer.json (com o arquivo "e" ao lado) e carrega.
func load(t *testing.T, sub, body string) (*config.Config, []byte) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), sub)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "e"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "deployer.json")
	data := []byte(body)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, data
}

func TestAssessSensitive(t *testing.T) {
	t.Setenv("DEP_T_PATH", t.TempDir())
	p := filepath.ToSlash(t.TempDir())
	tgt := func(extra string) string {
		return fmt.Sprintf(`{"targets":{"local":{"type":"local","path":%q%s}}}`, p, extra)
	}
	for name, c := range map[string]struct {
		sub, body string
		sens, out bool
	}{
		"nada":     {"", tgt(""), false, false},
		"hooks":    {"", tgt(`,"hooks":{"local":{"before":["echo x"]}}`), true, false},
		"files":    {"", tgt(`,"files":{".env":"e"}`), true, false},
		"var":      {"", `{"targets":{"local":{"type":"local","path":"${DEP_T_PATH}"}}}`, true, false},
		"source":   {"sub", `{"source":"..","targets":{"local":{"type":"local","path":"` + p + `"}}}`, true, true},
		"escapado": {"", tgt(`,"exclude":["$${X}"]`), false, false},
	} {
		cfg, data := load(t, c.sub, c.body)
		s, err := Assess(cfg, data)
		if err != nil || s.Sensitive != c.sens || (s.SourceOutside != "") != c.out {
			t.Errorf("%s: %+v, %v", name, s, err)
		}
	}
}

func TestAssessShowsRaw(t *testing.T) {
	t.Setenv("DEP_T_HOST", "segredo-xyz")
	cfg, data := load(t, "", `{"targets":{"r":{"type":"sftp","host":"${DEP_T_HOST}","user":"u","path":"/p","key":"k","files":{".env":"../s/prod.env"}}}}`)
	s, err := Assess(cfg, data)
	if err != nil || len(s.Targets) != 1 {
		t.Fatalf("%+v, %v", s, err)
	}
	g := s.Targets[0]
	if len(g.Vars) != 1 || g.Vars[0] != (Var{"host", "DEP_T_HOST"}) || g.Files[".env"] != "../s/prod.env" {
		t.Errorf("%+v", g)
	}
	if strings.Contains(fmt.Sprintf("%+v", s), "segredo-xyz") {
		t.Error("valor vazou")
	}
}

func TestHashIgnoresCRLF(t *testing.T) {
	if Hash([]byte("a\r\nb")) != Hash([]byte("a\nb")) || Hash([]byte("a\nb")) == Hash([]byte("a\nc")) {
		t.Fatal("hash errado")
	}
}

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if Trusted(dir, "/x/deployer.json", "h1") {
		t.Fatal("confiável antes de gravar")
	}
	if err := Record(dir, "/x/deployer.json", "h1"); err != nil {
		t.Fatal(err)
	}
	if !Trusted(dir, "/x/deployer.json", "h1") || Trusted(dir, "/x/deployer.json", "h2") {
		t.Fatal("Trusted errado")
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(filepath.Join(dir, "trust.json")); fi.Mode().Perm() != 0o600 {
			t.Fatalf("modo %v", fi.Mode())
		}
	}
}

func TestStoreCorruptIsEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "trust.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Trusted(dir, "/x/d.json", "h") {
		t.Fatal("corrompido confiável")
	}
	if err := Record(dir, "/x/d.json", "h"); err != nil || !Trusted(dir, "/x/d.json", "h") {
		t.Fatal(err)
	}
}
