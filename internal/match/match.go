// Package match implements gitignore-style exclusion patterns.
package match

import (
	"fmt"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

type rule struct {
	raw     string // original text, used by Rule
	glob    string // pattern handed to doublestar
	negate  bool
	dirOnly bool
}

// Matcher decides whether a relative path is excluded.
type Matcher struct{ rules []rule }

// New compiles patterns. As in gitignore, a pattern starting with "#" is a comment, unescaped
// trailing spaces are dropped, and "\#", "\!" and "\ " match those characters literally.
// deployer.json and .git/ are always excluded first.
func New(patterns []string) (*Matcher, error) {
	return compile([]string{"/deployer.json", ".git/"}, patterns)
}

// NewBare is New without the fixed exclusions (sources of the pull command).
func NewBare(patterns []string) (*Matcher, error) { return compile(nil, patterns) }

func compile(fixed, patterns []string) (*Matcher, error) {
	m := &Matcher{}
	for i, p := range slices.Concat(fixed, patterns) {
		i -= len(fixed) // index counts only the user's patterns
		if strings.HasPrefix(p, "#") {
			continue
		}
		r := rule{raw: p}
		g := p
		for strings.HasSuffix(g, " ") && !strings.HasSuffix(g, `\ `) {
			g = g[:len(g)-1]
		}
		if strings.HasPrefix(g, "!") {
			r.negate, g = true, g[1:]
		}
		if strings.HasSuffix(g, "/") {
			r.dirOnly, g = true, strings.TrimSuffix(g, "/")
		}
		if strings.Trim(g, "/") == "" {
			return nil, fmt.Errorf("padrão inválido #%d %q: vazio", i, p)
		}
		if strings.Contains(g, "/") || g == "**" { // "**" alone: everything below the root
			g = strings.TrimPrefix(g, "/")
		} else {
			g = "**/" + g
		}
		if !doublestar.ValidatePattern(g) {
			return nil, fmt.Errorf("padrão inválido #%d %q", i, p)
		}
		r.glob = g
		m.rules = append(m.rules, r)
	}
	return m, nil
}

// Literal returns a pattern that excludes exactly rel (slash-separated, relative to the root).
func Literal(rel string) string {
	var b strings.Builder
	b.WriteByte('/')
	for i, c := range rel {
		if strings.ContainsRune(`\*?[]{}`, c) || (c == ' ' && i == len(rel)-1) {
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// decide applies the last matching rule to rel only (no parent check).
func (m *Matcher) decide(rel string, isDir bool) (bool, string) {
	excluded, raw := false, ""
	for _, r := range m.rules {
		if r.dirOnly && !isDir {
			continue
		}
		if base, ok := strings.CutSuffix(r.glob, "/**"); ok {
			// "a/**" matches the contents of a, not a itself.
			if self, _ := doublestar.Match(base, rel); self {
				continue
			}
		}
		if ok, _ := doublestar.Match(r.glob, rel); ok {
			excluded, raw = !r.negate, r.raw
		}
	}
	return excluded, raw
}

// walk returns the verdict and deciding pattern for rel. A path under an
// excluded directory stays excluded; "!" cannot re-include it.
func (m *Matcher) walk(rel string, isDir bool) (bool, string) {
	for i := 0; i < len(rel); i++ {
		if rel[i] == '/' {
			if ex, raw := m.decide(rel[:i], true); ex {
				return true, raw
			}
		}
	}
	return m.decide(rel, isDir)
}

// Rule returns the pattern that decided rel, or "".
func (m *Matcher) Rule(rel string, isDir bool) string {
	_, raw := m.walk(rel, isDir)
	return raw
}

// Excluded reports whether rel (slash-separated, no leading slash) is excluded.
func (m *Matcher) Excluded(rel string, isDir bool) bool {
	ex, _ := m.walk(rel, isDir)
	return ex
}
