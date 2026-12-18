package transport

import "testing"

func TestUnixModeRoundTrip(t *testing.T) {
	for _, u := range []uint32{0, 0o644, 0o755, 0o2775, 0o1777, 0o4755, 0o7777} {
		if got := UnixMode(FileMode(u)); got != u {
			t.Fatalf("%o -> %o", u, got)
		}
	}
}
