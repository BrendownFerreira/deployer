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

func TestModuleVersion(t *testing.T) {
	for in, want := range map[string]string{
		"v0.2.0":        "0.2.0",
		"v0.3.0-beta.1": "0.3.0-beta.1",
		"v0.2.1-0.20261222120000-849e16fabcde+dirty": "0.2.1-0.20261222120000-849e16fabcde+dirty",
		"(devel)": "dev",
		"":        "dev",
	} {
		if got := moduleVersion(in); got != want {
			t.Errorf("moduleVersion(%q) = %q, quero %q", in, got, want)
		}
	}
}
