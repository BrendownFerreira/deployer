package pull

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Um programa segura o arquivo aberto, grava e solta durante os 300 ms de repetição do rename: a
// conferência feita só antes da primeira tentativa deixaria passar.
func TestGetRechecksOnEveryRenameTry(t *testing.T) {
	x := destFixture(t)
	p := filepath.Join(x.proj, "in", "f")
	write(t, p, "velho")
	u, _ := syscall.UTF16PtrFromString(p)
	h, err := syscall.CreateFile(u, syscall.GENERIC_READ|syscall.GENERIC_WRITE, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tr := during{Transport: x.tr, act: func() {
		time.AfterFunc(120*time.Millisecond, func() {
			var n uint32
			syscall.WriteFile(h, []byte("EDITADO AQUI"), &n, nil)
			syscall.CloseHandle(h)
		})
	}}
	if _, err := x.d.Get(bg, tr, x.from, "f", x.item(t, "f", Download)); !errors.Is(err, ErrLocalChanged) {
		t.Fatalf("err = %v", err)
	}
	if got := read(t, p); got != "EDITADO AQUI" {
		t.Fatalf("sobrescreveu a edição: %q", got)
	}
}
