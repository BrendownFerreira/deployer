package local

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

// O envio com dono anda pela pasta aberta: link no meio é recusado, e link no lugar do arquivo é trocado por ele.
func TestWriteIn(t *testing.T) {
	root := t.TempDir()
	other := filepath.Join(root, "other")
	up := filepath.Join(root, "up")
	if err := errors.Join(os.Mkdir(other, 0o755), os.Mkdir(up, 0o755), os.WriteFile(filepath.Join(other, "f"), []byte("velho"), 0o644)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Symlink(filepath.Join("..", "other"), filepath.Join(up, "meio")), os.Symlink(filepath.Join("..", "other", "f"), filepath.Join(up, "item"))); err != nil {
		t.Skipf("sem permissão para criar links: %v", err)
	}
	l, r := New(1).(*local), filepath.ToSlash(root)
	nochown := func(*os.File) error { return nil }
	read := func(p string) string {
		b, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		return string(b)
	}
	if _, err := l.writeIn(r, "up/meio/f", strings.NewReader("novo"), 0o644, nochown); err == nil || read("other/f") != "velho" {
		t.Error("link no meio seguido:", err, read("other/f"))
	}
	for _, rel := range []string{"up/item", "up/a"} {
		if _, err := l.writeIn(r, rel, strings.NewReader("novo"), 0o644, nochown); err != nil || read(rel) != "novo" || read("other/f") != "velho" {
			t.Error(rel, err, read(rel), read("other/f"))
		}
	}
	if _, err := l.writeIn(r, "up/b", iotest.ErrReader(io.ErrUnexpectedEOF), 0o644, nochown); err == nil {
		t.Error("erro de leitura perdido")
	}
	got, err := os.ReadDir(up)
	if err != nil || len(got) != 3 { // a, item, meio
		t.Error("sobrou temporário:", got, err)
	}
}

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
