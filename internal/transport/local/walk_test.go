package local

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Nem o item nem uma pasta do caminho podem ser um link, mesmo que leve para dentro da raiz. A raiz pode.
func TestOpenItem(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "root")
	err := errors.Join(
		os.MkdirAll(filepath.Join(root, "app", "d"), 0o755),
		os.MkdirAll(filepath.Join(root, "uploads", "x"), 0o755),
		os.WriteFile(filepath.Join(root, "uploads", "x", "f"), nil, 0o644),
		os.MkdirAll(filepath.Join(tmp, "fora"), 0o755),
		os.WriteFile(filepath.Join(root, "app", "d", "config.php"), nil, 0o644),
		os.WriteFile(filepath.Join(tmp, "fora", "shadow"), nil, 0o600),
	)
	if err != nil {
		t.Fatal(err)
	}
	for to, link := range map[string]string{
		filepath.Join("..", "app"):                    filepath.Join(root, "uploads", "sub"),
		filepath.Join(tmp, "fora"):                    filepath.Join(root, "uploads", "fora"),
		filepath.Join("..", "app", "d", "config.php"): filepath.Join(root, "uploads", "item"),
		root: filepath.Join(tmp, "raiz"),
		"x":  filepath.Join(root, "uploads", "perto"),
	} {
		if err := os.Symlink(to, link); err != nil {
			t.Skipf("sem permissão para criar links: %v", err)
		}
	}
	for _, r := range []string{root, filepath.Join(tmp, "raiz")} {
		for rel, name := range map[string]string{"app/d/config.php": "config.php", "app": "app"} {
			rt, got, err := openItem(filepath.ToSlash(r), rel)
			if err != nil || got != name {
				t.Fatal(r, rel, got, err)
			}
			if _, err := rt.Lstat(got); err != nil {
				t.Error(err)
			}
			rt.Close()
		}
	}
	for _, rel := range []string{"uploads/sub/d/config.php", "uploads/sub/d", "uploads/fora/shadow", "uploads/item", "uploads/perto/f", "nao/existe"} {
		if rt, _, err := openItem(filepath.ToSlash(root), rel); err == nil {
			rt.Close()
			t.Error("link seguido:", rel)
		}
	}
}
