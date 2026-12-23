package scan

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/match"
	"github.com/BrendownFerreira/deployer/internal/perm"
)

func write(t *testing.T, root, rel, content string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func run(t *testing.T, root string, excl []string, cache string) (Result, error) {
	t.Helper()
	m, err := match.New(excl)
	if err != nil {
		t.Fatal(err)
	}
	r, err := perm.New(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return Scan(context.Background(), root, m, r, cache)
}

func TestScanBasic(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.txt", "hi")
	write(t, root, "storage/logs/x.log", "x")
	write(t, root, ".git/HEAD", "ref")
	write(t, root, "deployer.json", "{}")
	res, err := run(t, root, []string{"storage/logs/*"}, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range res.Entries {
		got = append(got, string(e.Kind)+":"+e.Path)
	}
	want := []string{"file:a.txt", "dir:storage", "dir:storage/logs"}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("got %v want %v", got, want)
	}
	if res.Entries[0].Hash == "" || res.Entries[0].Size != 2 || res.Entries[0].Mode != "0644" {
		t.Fatalf("%+v", res.Entries[0])
	}
}

func TestScanHashCache(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(t.TempDir(), "cache.json")
	p := write(t, root, "a.txt", "aaaa")
	r1, err := run(t, root, nil, cache)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := run(t, root, nil, cache)
	if err != nil {
		t.Fatal(err)
	}
	if r1.Entries[0].Hash != r2.Entries[0].Hash {
		t.Fatal("hash differs")
	}
	// prova que o cache é usado: um hash sentinela com mesmo size/mtime deve voltar
	raw, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]cacheEntry
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	ce, ok := c["a.txt"]
	if !ok {
		t.Fatal("a.txt not cached")
	}
	ce.Hash = "sentinel"
	c["a.txt"] = ce
	raw, _ = json.Marshal(c)
	if err := os.WriteFile(cache, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	rs, err := run(t, root, nil, cache)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Entries[0].Hash != "sentinel" {
		t.Fatalf("cache not used: %s", rs.Entries[0].Hash)
	}
	if err := os.WriteFile(p, []byte("bbbb"), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(p, future, future); err != nil {
		t.Fatal(err)
	}
	r3, err := run(t, root, nil, cache)
	if err != nil {
		t.Fatal(err)
	}
	if r3.Entries[0].Hash == r1.Entries[0].Hash {
		t.Fatal("hash not updated")
	}
}

func TestScanCaseCollision(t *testing.T) {
	root := t.TempDir()
	write(t, root, "A.txt", "1")
	write(t, root, "a.txt", "2")
	if entries, _ := os.ReadDir(root); len(entries) < 2 {
		t.Skip("filesystem is case-insensitive")
	}
	_, err := run(t, root, nil, "")
	if !errors.Is(err, ErrCaseCollision) {
		t.Fatalf("err = %v", err)
	}
}

func TestScanSymlinkWarning(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.txt", "1")
	if err := os.Symlink(filepath.Join(root, "a.txt"), filepath.Join(root, "link")); err != nil {
		t.Skip("symlink not permitted:", err)
	}
	res, err := run(t, root, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) == 0 || res.Warnings[0] != "symlink ignorado: link" {
		t.Fatalf("%v", res.Warnings)
	}
}

func TestScanSkipsTemps(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.txt", "hi")
	write(t, root, "in/pull.0011aabbccddeeff.deployer-tmp", "x")
	write(t, root, "x.0a.deployer-tmp/b.txt", "x") // só o arquivo é temporário, não a pasta
	res, err := run(t, root, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range res.Entries {
		got = append(got, e.Path)
	}
	if !slices.Equal(got, []string{"a.txt", "in", "x.0a.deployer-tmp", "x.0a.deployer-tmp/b.txt"}) || len(res.Warnings) != 0 {
		t.Fatalf("got %v, avisos %v", got, res.Warnings)
	}
}
