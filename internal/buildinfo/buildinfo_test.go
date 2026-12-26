package buildinfo

import "testing"

func TestString(t *testing.T) {
	t.Cleanup(func() { Version, Commit, Date = "dev", "", "" })
	for _, c := range []struct{ version, commit, date, want string }{
		{"1.2.0", "abc1234", "2026-12-18", "deployer v1.2.0 (abc1234, 2026-12-18)"},
		{"0.3.0-beta.1", "", "", "deployer v0.3.0-beta.1"},
		{"0.2.1-0.20261223151434-dcafdb3d1c5a", "", "", "deployer v0.2.1-0.20261223151434-dcafdb3d1c5a (versão de desenvolvimento)"},
		{"0.2.1-0.20261223151434-dcafdb3d1c5a+dirty", "", "", "deployer v0.2.1-0.20261223151434-dcafdb3d1c5a+dirty (versão de desenvolvimento)"},
		{"0.3.0+dirty", "", "", "deployer v0.3.0+dirty (versão de desenvolvimento)"},
		{"dev", "", "", "deployer dev (versão de desenvolvimento)"},
	} {
		if Version, Commit, Date = c.version, c.commit, c.date; String() != c.want {
			t.Errorf("%q, quero %q", String(), c.want)
		}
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
