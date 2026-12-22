package local

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// A origem pode ser um link de pasta: Follow diz que é pasta, e o List a percorre.
func TestFollowAndListLinkedDir(t *testing.T) {
	dir := t.TempDir()
	real, name := filepath.Join(dir, "real"), filepath.Join(dir, "atalho")
	os.MkdirAll(filepath.Join(real, "s"), 0o755)
	os.WriteFile(filepath.Join(real, "s", "f"), []byte("x"), 0o644)
	if runtime.GOOS == "windows" {
		if o, err := exec.Command("cmd", "/c", "mklink", "/J", name, real).CombinedOutput(); err != nil {
			t.Fatal(string(o))
		}
	} else if err := os.Symlink(real, name); err != nil {
		t.Fatal(err)
	}
	tr := New(1).(*local)
	if i, err := tr.Follow(context.Background(), name); err != nil || !i.Dir || i.Special {
		t.Fatalf("Follow = %+v, %v", i, err)
	}
	is, err := tr.List(context.Background(), name, nil)
	if err != nil || len(is) != 2 {
		t.Fatalf("List = %+v, %v", is, err)
	}
	is, err = tr.List(context.Background(), dir, nil) // de fora, o link aparece e não é percorrido
	for _, i := range is {
		if i.Path == "atalho" && (i.Dir || !i.Symlink && !i.Special) {
			t.Fatalf("atalho = %+v", i)
		}
	}
	if err != nil || len(is) != 4 {
		t.Fatalf("List = %+v, %v", is, err)
	}
	os.RemoveAll(real)
	if i, err := tr.Follow(context.Background(), name); err == nil {
		t.Fatalf("link quebrado: %+v", i)
	}
}

// No Windows os dados da pasta atrasam enquanto outro programa mantém o arquivo aberto.
func TestListSeesOpenFileSize(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	os.WriteFile(p, nil, 0o644)
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString("123")
	is, err := New(1).List(context.Background(), dir, nil)
	if err != nil || len(is) != 1 || is[0].Size != 3 {
		t.Fatalf("List = %+v, %v", is, err)
	}
}

func TestFetchFollowsFileLink(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ultimo")
	os.WriteFile(filepath.Join(dir, "a"), []byte("12345"), 0o644)
	if err := os.Symlink(filepath.Join(dir, "a"), p); err != nil {
		t.Skip("o sistema não deixa criar symlink")
	}
	tr := New(1).(*local)
	want, err := tr.Follow(context.Background(), p)
	if err != nil || want.Size != 5 || want.Symlink {
		t.Fatalf("Follow = %+v, %v", want, err)
	}
	d, _ := os.Create(filepath.Join(dir, "d"))
	defer d.Close()
	if grew, err := tr.Fetch(context.Background(), p, want, d); grew || err != nil {
		t.Fatalf("Fetch = %v, %v", grew, err)
	}
}
