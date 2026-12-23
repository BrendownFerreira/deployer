package pull

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/paths"
)

func save(t *testing.T, g *Registry) {
	t.Helper()
	if err := g.Save(bg); err != nil {
		t.Fatal(err)
	}
}

// saved devolve o único arquivo de registro em <dir>/pull.
func saved(t *testing.T, dir string) string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, "pull", "*"))
	if err != nil || len(m) != 1 {
		t.Fatalf("arquivos = %q, %v", m, err)
	}
	return m[0]
}

func TestRegistryRoundTrip(t *testing.T) {
	dir := t.TempDir()
	k := Key{Config: "c"}
	t1 := time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.FixedZone("a", -3*3600))
	t2 := time.Date(2025, 6, 7, 8, 9, 10, 987654321, time.FixedZone("b", 5*3600+1800))
	g := OpenRegistry(dir, k)
	g.Set("a/b.log", Rec{5, t1, 6, t2})
	save(t, g)

	g = OpenRegistry(dir, k)
	got := g.Get("a/b.log")
	if got == nil || got.Size != 5 || got.LocalSize != 6 || !got.MTime.Equal(t1) || !got.LocalMTime.Equal(t2) {
		t.Fatalf("got %+v", got)
	}
	if g.Get("nada") != nil {
		t.Fatal("nada")
	}
	p := saved(t, dir)
	if !regexp.MustCompile(`^[0-9a-f]{64}\.json$`).MatchString(filepath.Base(p)) {
		t.Fatalf("nome %q", p)
	}
	if fi, err := os.Stat(p); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("modo %v, %v", fi.Mode(), err)
	}
}

func TestRegistryKey(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "deployer.json")
	dest := filepath.Join(t.TempDir(), "destino")
	tg := &config.Target{Name: "alvo", Type: "sftp", Host: "servidor.exemplo", Port: 2222, User: "fulano", Path: "/srv/app"}
	k := KeyOf(cfg, tg, dest, &config.PullSource{Path: "dumps/dia"})
	if want := (Key{paths.Real(cfg), "alvo", "sftp", "servidor.exemplo", 2222, "fulano", "/srv/app", "dumps/dia", paths.Real(dest)}); k != want {
		t.Fatalf("KeyOf = %+v", k)
	}

	base := OpenRegistry("d", k).file
	for i := range reflect.TypeFor[Key]().NumField() {
		other := k
		f := reflect.ValueOf(&other).Elem().Field(i)
		if f.Kind() == reflect.Int {
			f.SetInt(f.Int() + 1)
		} else {
			f.SetString(f.String() + "x")
		}
		if OpenRegistry("d", other).file == base {
			t.Errorf("%s não muda o nome", reflect.TypeFor[Key]().Field(i).Name)
		}
	}

	dir := t.TempDir()
	g := OpenRegistry(dir, k)
	g.Set("f", Rec{})
	save(t, g)
	p := saved(t, dir)
	all := filepath.Base(p) + read(t, p)
	for _, s := range []string{"servidor.exemplo", "fulano", "srv", "dumps", "destino", "deployer.json"} {
		if strings.Contains(all, s) {
			t.Errorf("%q aparece no registro", s)
		}
	}
}

func TestRegistryMerges(t *testing.T) {
	dir := t.TempDir()
	a, b := OpenRegistry(dir, Key{}), OpenRegistry(dir, Key{})
	a.Set("a", Rec{Size: 1})
	save(t, a)
	b.Set("b", Rec{Size: 2})
	save(t, b)
	g := OpenRegistry(dir, Key{})
	if g.Get("a") == nil || g.Get("b") == nil {
		t.Fatalf("a=%v b=%v", g.Get("a"), g.Get("b"))
	}
}

func TestRegistryCorruptIsEmpty(t *testing.T) {
	for _, content := range []string{"{", "null"} {
		dir := t.TempDir()
		write(t, OpenRegistry(dir, Key{}).file, content)
		g := OpenRegistry(dir, Key{})
		if g.Get("a") != nil {
			t.Fatalf("%q: não vazio", content)
		}
		g.Set("a", Rec{Size: 1})
		save(t, g)
		if OpenRegistry(dir, Key{}).Get("a") == nil {
			t.Fatalf("%q: não gravou", content)
		}
	}
}

func TestRegistryCancelledStillSaves(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(bg)
	cancel()
	g := OpenRegistry(dir, Key{})
	g.Set("a", Rec{Size: 1})
	if err := g.Save(context.WithoutCancel(ctx)); err != nil {
		t.Fatal(err)
	}
	saved(t, dir)
}
