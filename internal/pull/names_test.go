package pull

import (
	"maps"
	"runtime"
	"slices"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

func TestRefuse(t *testing.T) {
	bad := []string{".git", ".GIT/config", "a/.git/hooks/pre-commit", "git~1", "GIT~2/x", "GI2837~1", "HEAD", "bare/head",
		"../x", "/x", "a/../b", "a//b", "", "a\x00b"}
	good := []string{"a.log", ".gitignore", ".github/x", "gitea.log", "backup~1.sql", "HEAD.txt", "deployer.json", "ação.sql", "$(touch x).log", "agit~1", "gi~x"}
	if runtime.GOOS == "windows" {
		bad = append(bad, "x.", "x ", ".git ", ".git.", "a./b", "a:b", `a\b`, "NUL", ".git::$INDEX_ALLOCATION",
			"a<b", "a>b", `a"b`, "a|b", "a?b", "a*b", "a\nb", "a\x1fb/c")
	}
	for _, n := range bad {
		if Refuse(n) == "" {
			t.Errorf("%q aceito", n)
		}
	}
	for _, n := range good {
		if why := Refuse(n); why != "" {
			t.Errorf("%q recusado: %s", n, why)
		}
	}
}

func TestCaseClashes(t *testing.T) {
	var in []transport.Info
	for _, p := range []string{"a.log", "A.log", "Logs/x", "logs/y", "só/um", "z"} {
		in = append(in, transport.Info{Path: p})
	}
	got := slices.Sorted(maps.Keys(CaseClashes(in)))
	if !slices.Equal(got, []string{"A.log", "Logs/x", "a.log", "logs/y"}) {
		t.Fatalf("got %q", got)
	}
}
