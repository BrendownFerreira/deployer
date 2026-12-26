package transport

import (
	"io/fs"
	"testing"
)

func TestUnixModeRoundTrip(t *testing.T) {
	for _, u := range []uint32{0, 0o644, 0o755, 0o2775, 0o1777, 0o4755, 0o7777} {
		if got := UnixMode(FileMode(u)); got != u {
			t.Fatalf("%o -> %o", u, got)
		}
	}
}

func TestIsSpecial(t *testing.T) {
	for m, want := range map[fs.FileMode]bool{
		0o644: false, fs.ModeDir | 0o755: false, fs.ModeSymlink | 0o777: false, fs.ModeNamedPipe | 0o644: true,
	} {
		if got := IsSpecial(m); got != want {
			t.Errorf("IsSpecial(%v) = %v, quer %v", m, got, want)
		}
	}
}

// Um alvo local em compartilhamento UNC (\\nas\sites\app vira //nas/sites/app) precisa manter o
// "//": sem ele o Windows grava em C:\nas\... enquanto a listagem lê o compartilhamento.
func TestJoinKeepsUNCPrefix(t *testing.T) {
	for _, c := range [][3]string{
		{"//nas/sites/app", "x", "//nas/sites/app/x"},
		{"//nas/sites/app/", "a/../b", "//nas/sites/app/b"},
		{"/srv/app", "x", "/srv/app/x"},
		{"///srv/app", "x", "/srv/app/x"},
		{"app", "x", "app/x"},
		{"", "x", "x"},
	} {
		if got := Join(c[0], c[1]); got != c[2] {
			t.Errorf("Join(%q, %q) = %q, quer %q", c[0], c[1], got, c[2])
		}
	}
}

func TestIsTemp(t *testing.T) {
	for p, want := range map[string]bool{
		"a.txt.0a1b2c3d4e5f6789.deployer-tmp":     true, // sftp, ftp
		"d/config.php.3141592653.deployer-tmp":    true, // local (os.CreateTemp)
		"sobra.deployer-tmp":                      false,
		".0a1b.deployer-tmp":                      false,
		"a..deployer-tmp":                         false,
		"a.txt.xyz.deployer-tmp":                  false,
		"a.txt.0a1b2c3d4e5f6789.deployer-tmp.bak": false,
	} {
		if got := IsTemp(p); got != want {
			t.Errorf("IsTemp(%q) = %v, quer %v", p, got, want)
		}
	}
}
