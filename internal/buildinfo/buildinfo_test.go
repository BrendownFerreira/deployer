package buildinfo

import "testing"

func TestStringDev(t *testing.T) {
	if got := String(); got != "deployer dev" {
		t.Fatalf("got %q", got)
	}
}

func TestStringRelease(t *testing.T) {
	Version, Commit, Date = "1.2.0", "abc1234", "2026-12-18"
	t.Cleanup(func() { Version, Commit, Date = "dev", "", "" })
	if got := String(); got != "deployer 1.2.0 (abc1234, 2026-12-18)" {
		t.Fatalf("got %q", got)
	}
}
