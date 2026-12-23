package pull

import (
	"maps"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

func TestRefuse(t *testing.T) {
	bad := []string{".git", ".GIT/config", "a/.git/hooks/pre-commit", "git~1", "GIT~2/x", "GI2837~1", "HEAD", "bare/head",
		"../x", "/x", "a/../b", "a//b", "", "a\x00b",
		".g\u200cit/config", "\ufeff.git", "HE\u200cAD", "a/.gi\u202et/x", "gi\u200ct~1", ".gi\u206at", "g\u200cit~1", ".g\u200fit"}
	good := []string{"a.log", ".gitignore", ".github/x", "gitea.log", "backup~1.sql", "HEAD.txt", "deployer.json", "ação.sql", "$(touch x).log", "agit~1", "gi~x",
		"\U0001F468\u200d\U0001F469.png"}
	if runtime.GOOS == "windows" {
		bad = append(bad, "x.", "x ", ".git ", ".git.", "a./b", "a:b", `a\b`, "NUL", ".git::$INDEX_ALLOCATION",
			"a<b", "a>b", `a"b`, "a|b", "a?b", "a*b", "a\nb", "a\x1fb/c")
	}
	// Limite por segmento: 255 unidades UTF-16 no Windows, 255 bytes nos outros.
	r := strings.Repeat
	long := []string{r("a", 256), "x/" + r("a", 256) + "/y"}
	good = append(good, r("a", 255), r("a", 255)+"/"+r("a", 255))
	if runtime.GOOS == "windows" {
		good = append(good, r("ç", 255), r("\U0001F600", 127)+"a")
		long = append(long, r("ç", 256), r("\U0001F600", 128))
	} else {
		good = append(good, r("ç", 127)+"a")
		long = append(long, r("ç", 128))
	}
	for _, n := range long {
		if why := Refuse(n); why != "nome comprido demais para este sistema" {
			t.Errorf("%d bytes: %q", len(n), why)
		}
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

// O limite de cada sistema, conferido em todos: o macOS aceita só o que cabe nas duas contas.
func TestTooLong(t *testing.T) {
	r := strings.Repeat
	for _, c := range []struct {
		seg                    string
		windows, darwin, linux bool
	}{
		{r("a", 255), false, false, false},
		{r("a", 256), true, true, true},
		{r("ç", 127) + "a", false, false, false},
		{r("ç", 128), false, true, true},
		{r("ç", 256), true, true, true},
		{r("\U0001F600", 64), false, true, true},
		{r("\U0001F600", 128), true, true, true},
	} {
		for goos, want := range map[string]bool{"windows": c.windows, "darwin": c.darwin, "linux": c.linux} {
			if got := tooLong(goos, c.seg); got != want {
				t.Errorf("%s, %d bytes: %v", goos, len(c.seg), got)
			}
		}
	}
}

func TestCaseClashes(t *testing.T) {
	var in []transport.Info
	for _, p := range []string{"a.log", "A.log", "Logs/x", "logs/y", "só/um", "z", "d\u200cb.sql", "DB.sql"} {
		in = append(in, transport.Info{Path: p})
	}
	got := slices.Sorted(maps.Keys(CaseClashes(in)))
	if !slices.Equal(got, []string{"A.log", "DB.sql", "Logs/x", "a.log", "d\u200cb.sql", "logs/y"}) {
		t.Fatalf("got %q", got)
	}
}
