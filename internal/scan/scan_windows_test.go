package scan

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// Dois arquivos abertos por outro programa: o erro cita os dois numa linha só (a quebra sairia como \x0a no terminal).
func TestLockedFilesErrorIsOneLine(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"a.db", "b.db"} {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		u, _ := syscall.UTF16PtrFromString(p)
		h, err := syscall.CreateFile(u, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer syscall.CloseHandle(h)
	}
	_, err := run(t, dir, nil, "")
	if err == nil || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), "a.db") || !strings.Contains(err.Error(), "b.db") {
		t.Fatalf("erro: %q", err)
	}
}
