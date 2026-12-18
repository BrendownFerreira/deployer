// Package match implements gitignore-style exclusion patterns.
package match

import (
	"fmt"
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

// New compiles patterns. Gitignore escapes (\#, \!) and trailing-space trimming are not supported. deployer.json and .git/ are always excluded first.
func New(patterns []string) (*Matcher, error) {
	all := append([]string{"/deployer.json", ".git/"}, patterns...)
	m := &Matcher{}
	for i, p := range all {
		i -= 2 // index counts only the user's patterns
		r := rule{raw: p}
		g := p
		if strings.HasPrefix(g, "!") {
			r.negate, g = true, g[1:]
		}
		if strings.HasSuffix(g, "/") {
			r.dirOnly, g = true, strings.TrimSuffix(g, "/")
		}
		if strings.Trim(g, "/") == "" {
			return nil, fmt.Errorf("invalid pattern #%d %q: empty", i, p)
		}
		if strings.Contains(g, "/") {
			g = strings.TrimPrefix(g, "/")
		} else {
			g = "**/" + g
		}
		if !doublestar.ValidatePattern(g) {
			return nil, fmt.Errorf("invalid pattern #%d %q", i, p)
		}
		r.glob = g
		m.rules = append(m.rules, r)
	}
	return m, nil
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
