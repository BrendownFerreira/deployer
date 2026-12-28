package perm

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/config"
)

func rule(p, v string) config.Rule { return config.Rule{Pattern: p, Value: config.RuleValue{Both: v}} }

func mustNew(t *testing.T, root, target *config.Permissions) *Resolver {
	t.Helper()
	r, err := New(root, target)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestMode(t *testing.T) {
	r := mustNew(t, &config.Permissions{Preset: "laravel"}, nil)
	for _, c := range []struct {
		rel   string
		isDir bool
		want  uint32
	}{
		{"storage", true, 0o775},
		{"storage/logs", true, 0o775},
		{"storage/app/x.txt", false, 0o664},
		{"artisan", false, 0o755},
		{"public/index.php", false, 0o644},
		{"public", true, 0o755},
	} {
		if got := r.Mode(c.rel, c.isDir); got != c.want {
			t.Errorf("Mode(%q,%v) = %04o, want %04o", c.rel, c.isDir, got, c.want)
		}
	}
}

func TestObjectValue(t *testing.T) {
	r := mustNew(t, &config.Permissions{Rules: []config.Rule{
		{Pattern: "public/uploads/**", Value: config.RuleValue{Dir: "2775", File: "0664"}},
	}}, nil)
	if got := r.Mode("public/uploads/a", true); got != 0o2775 {
		t.Errorf("dir = %04o", got)
	}
	if got := r.Mode("public/uploads/a", false); got != 0o664 {
		t.Errorf("file = %04o", got)
	}
}

func TestOctalResets(t *testing.T) {
	r := mustNew(t, &config.Permissions{Rules: []config.Rule{rule("x", "g+w"), rule("x", "0600")}}, nil)
	if got := r.Mode("x", false); got != 0o600 {
		t.Errorf("got %04o", got)
	}
}

func TestTargetAfterRoot(t *testing.T) {
	r := mustNew(t,
		&config.Permissions{Rules: []config.Rule{rule("a", "0600")}},
		&config.Permissions{Rules: []config.Rule{rule("a", "g+r")}})
	if got := r.Mode("a", false); got != 0o640 {
		t.Errorf("got %04o", got)
	}
}

func TestSymbolic(t *testing.T) {
	for _, c := range []struct {
		val  string
		want uint32
	}{
		{"+x", 0o755}, {"o-r", 0o640}, {"g=rwx", 0o674}, {"u+s", 0o4644},
		{"g+s", 0o2644}, {"+t", 0o1644}, {"u+x,g+w", 0o764}, {"a=r", 0o444}, {"0640", 0o640}, {"755", 0o755},
	} {
		r := mustNew(t, &config.Permissions{Rules: []config.Rule{rule("f", c.val)}}, nil)
		if got := r.Mode("f", false); got != c.want {
			t.Errorf("%q: got %04o, want %04o", c.val, got, c.want)
		}
	}
}

func TestRuleDoesNotHitBuiltins(t *testing.T) {
	r := mustNew(t, &config.Permissions{Rules: []config.Rule{rule("x", "0600")}}, nil)
	if got := r.Mode("deployer.json", false); got != 0o644 {
		t.Errorf("deployer.json = %04o", got)
	}
	if got := r.Mode(".git/config", false); got != 0o644 {
		t.Errorf(".git/config = %04o", got)
	}
}

func TestExplain(t *testing.T) {
	r := mustNew(t, &config.Permissions{Preset: "laravel"}, nil)
	steps := r.Explain("artisan", false)
	want := []Step{
		{Source: "defaults", Value: "0644", Result: 0o644},
		{Source: "preset:laravel", Pattern: "/artisan", Value: "+x", Result: 0o755},
	}
	if len(steps) != len(want) {
		t.Fatalf("steps = %+v", steps)
	}
	for i := range want {
		if steps[i] != want[i] {
			t.Errorf("step %d = %+v, want %+v", i, steps[i], want[i])
		}
	}
}

func TestDefaultsOverride(t *testing.T) {
	r := mustNew(t, &config.Permissions{Defaults: &config.ModePair{File: "0600", Dir: "0700"}}, nil)
	if r.Mode("a", false) != 0o600 || r.Mode("d", true) != 0o700 {
		t.Error("defaults ignored")
	}
}

func TestUnknownPreset(t *testing.T) {
	if _, err := New(&config.Permissions{Preset: "nope"}, nil); err == nil {
		t.Error("want error")
	}
}

func TestInvalidValue(t *testing.T) {
	if _, err := New(&config.Permissions{Rules: []config.Rule{rule("x", "zzz")}}, nil); err == nil {
		t.Error("want error")
	}
}

func TestStickyOther(t *testing.T) {
	r := mustNew(t, &config.Permissions{Rules: []config.Rule{rule("d", "o+t")}}, nil)
	if got := r.Mode("d", true); got != 0o1755 {
		t.Errorf("got %04o", got)
	}
}

func TestRejectNegation(t *testing.T) {
	if _, err := New(&config.Permissions{Rules: []config.Rule{rule("!x", "0600")}}, nil); err == nil {
		t.Error("want error")
	}
}

func TestDefaultsMustBeOctal(t *testing.T) {
	if _, err := New(&config.Permissions{Defaults: &config.ModePair{File: "g+w"}}, nil); err == nil {
		t.Error("want error")
	}
}

func TestOrderRootThenTarget(t *testing.T) {
	// target defaults and rules still come before/after as per R8: defaults first, then root rules, then target rules.
	r := mustNew(t,
		&config.Permissions{Rules: []config.Rule{rule("a", "0600")}},
		&config.Permissions{Defaults: &config.ModePair{File: "0640"}, Rules: []config.Rule{rule("a", "0666")}})
	if got := r.Mode("a", false); got != 0o666 {
		t.Errorf("target rule must win, got %04o", got)
	}
	if got := r.Mode("b", false); got != 0o640 {
		t.Errorf("target defaults, got %04o", got)
	}
	r = mustNew(t,
		&config.Permissions{Rules: []config.Rule{rule("a", "g+w")}},
		&config.Permissions{Defaults: &config.ModePair{File: "0600"}})
	if got := r.Mode("a", false); got != 0o620 {
		t.Errorf("root rule after target defaults, got %04o", got)
	}
}

func TestTrailingSlashObjectRule(t *testing.T) {
	r := mustNew(t, &config.Permissions{Rules: []config.Rule{
		{Pattern: "public/uploads/", Value: config.RuleValue{Dir: "2775", File: "0664"}},
	}}, nil)
	if got := r.Mode("public/uploads", true); got != 0o2775 {
		t.Errorf("dir = %04o", got)
	}
	if got := r.Mode("public/uploads/f.png", false); got != 0o664 {
		t.Errorf("child file = %04o", got)
	}
}

func TestFilesMode(t *testing.T) {
	r, err := New(&config.Permissions{Preset: "laravel", Defaults: &config.ModePair{File: "0664"},
		Rules: []config.Rule{{Pattern: ".env", Value: config.RuleValue{Both: "g+r"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m := r.FilesMode(".env"); m != 0o640 {
		t.Fatalf(".env = %04o, quer 0640", m)
	}
	if m := r.FilesMode("config.prod.json"); m != 0o600 {
		t.Fatalf("sem regra = %04o, quer 0600", m)
	}
}

func TestFilesModeIgnoresPreset(t *testing.T) {
	r, err := New(&config.Permissions{Preset: "laravel"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m := r.FilesMode("storage/app.env"); m != 0o600 {
		t.Fatalf("preset não vale para files: %04o", m)
	}
}

// Usuário e grupo se decidem separados, na ordem das regras; a parte que ninguém define fica vazia.
func TestOwnerRules(t *testing.T) {
	r := mustNew(t,
		&config.Permissions{Owner: []config.OwnerRule{{Pattern: "*", Owner: "root:adm"}, {Pattern: "*.log", Owner: ":log"}}},
		&config.Permissions{Owner: []config.OwnerRule{{Pattern: "up/", Owner: "app"}, {Pattern: "up/keep.txt", Owner: "bob:staff"}}})
	for _, c := range []struct {
		path, user, group string
		dir               bool
	}{
		{"a.txt", "root", "adm", false},
		{"a.log", "root", "log", false},
		{"up", "app", "adm", true},
		{"up/f.log", "app", "log", false},
		{"up/keep.txt", "bob", "staff", false},
	} {
		if u, g := r.Owner(c.path, c.dir); u != c.user || g != c.group {
			t.Errorf("%s: %q:%q, queria %q:%q", c.path, u, g, c.user, c.group)
		}
	}
	if u, g := mustNew(t, nil, nil).Owner("a", false); u != "" || g != "" {
		t.Errorf("sem regra: %q:%q", u, g)
	}
	if _, err := New(&config.Permissions{Owner: []config.OwnerRule{{Pattern: "!a", Owner: "x"}}}, nil); err == nil {
		t.Error(`padrão com "!" aceito`)
	}
}

func TestOwnerKeepsFileOrder(t *testing.T) {
	var p config.Permissions
	if err := json.Unmarshal([]byte(`{"owner":{"z":"a","*":":b","m":"c:d"}}`), &p); err != nil {
		t.Fatal(err)
	}
	if want := []config.OwnerRule{{Pattern: "z", Owner: "a"}, {Pattern: "*", Owner: ":b"}, {Pattern: "m", Owner: "c:d"}}; !slices.Equal(p.Owner, want) {
		t.Errorf("%v", p.Owner)
	}
}
