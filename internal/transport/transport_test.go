package transport

import "testing"

func TestUnixModeRoundTrip(t *testing.T) {
	for _, u := range []uint32{0, 0o644, 0o755, 0o2775, 0o1777, 0o4755, 0o7777} {
		if got := UnixMode(FileMode(u)); got != u {
			t.Fatalf("%o -> %o", u, got)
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
