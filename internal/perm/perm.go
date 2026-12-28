// Package perm resolves the final unix mode of a path from defaults, a preset and user rules.
package perm

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/match"
)

// presets are named rule lists; user rules come after and can override them.
var presets = map[string][]config.Rule{
	"laravel": {
		{Pattern: "/storage/", Value: config.RuleValue{Both: "g+w"}},
		{Pattern: "storage/**", Value: config.RuleValue{Both: "g+w"}},
		{Pattern: "/bootstrap/cache/", Value: config.RuleValue{Both: "g+w"}},
		{Pattern: "bootstrap/cache/**", Value: config.RuleValue{Both: "g+w"}},
		{Pattern: "/artisan", Value: config.RuleValue{Both: "+x"}},
	},
}

type op struct {
	text  string
	apply func(uint32) uint32
}

type compiled struct {
	source, pattern string
	m               *match.Matcher
	file, dir       *op    // nil: the rule does not apply to that type
	user, group     string // owner rules only
}

// Resolver computes modes; build it once with New.
type Resolver struct {
	file, dir uint32
	rules     []compiled
	owners    []compiled
}

// Step is one stage of the calculation shown by Explain.
type Step struct {
	Source, Pattern, Value string // Source: "defaults" | "preset:<name>" | "rules"
	Result                 uint32
}

// New merges root then target permissions. Unknown presets and invalid values are errors.
func New(root, target *config.Permissions) (*Resolver, error) {
	r := &Resolver{file: 0o644, dir: 0o755}
	for _, p := range []*config.Permissions{root, target} {
		if p == nil {
			continue
		}
		if p.Defaults != nil {
			for _, d := range []struct {
				s   string
				dst *uint32
			}{{p.Defaults.File, &r.file}, {p.Defaults.Dir, &r.dir}} {
				if d.s == "" {
					continue
				}
				n, err := parseOctal(d.s)
				if err != nil {
					return nil, fmt.Errorf(`defaults só aceita modo octal, como "0644": %w`, err)
				}
				*d.dst = n
			}
		}
		if p.Preset != "" {
			pr, ok := presets[p.Preset]
			if !ok {
				return nil, fmt.Errorf("preset de permissions desconhecido: %q", p.Preset)
			}
			if err := r.add("preset:"+p.Preset, pr); err != nil {
				return nil, err
			}
		}
		if err := r.add("rules", p.Rules); err != nil {
			return nil, err
		}
		for _, o := range p.Owner {
			c, err := compile("owner", o.Pattern)
			if err != nil {
				return nil, err
			}
			c.user, c.group, _ = strings.Cut(o.Owner, ":")
			r.owners = append(r.owners, c)
		}
	}
	return r, nil
}

func (r *Resolver) add(source string, rules []config.Rule) error {
	for _, ru := range rules {
		c, err := compile(source, ru.Pattern)
		if err != nil {
			return err
		}
		for _, v := range []struct {
			s   string
			dst **op
		}{{pick(ru.Value.File, ru.Value.Both), &c.file}, {pick(ru.Value.Dir, ru.Value.Both), &c.dir}} {
			if v.s == "" {
				continue
			}
			o, err := parseOp(v.s)
			if err != nil {
				return fmt.Errorf("rule %q: %w", ru.Pattern, err)
			}
			*v.dst = &o
		}
		r.rules = append(r.rules, c)
	}
	return nil
}

func compile(source, pattern string) (compiled, error) {
	if strings.HasPrefix(pattern, "!") {
		return compiled{}, fmt.Errorf(`regra %q: permissions não aceita "!"`, pattern)
	}
	m, err := match.New([]string{pattern})
	return compiled{source: source, pattern: pattern, m: m}, err
}

func pick(specific, both string) string {
	if specific != "" {
		return specific
	}
	return both
}

// hit: the matcher always carries the built-in deployer.json and .git/ rules,
// so only count a match decided by the rule's own pattern. Broad patterns
// like *.json can still hit deployer.json; harmless, it is never uploaded.
func (c compiled) hit(rel string, isDir bool) bool {
	return c.m.Rule(rel, isDir) == c.pattern && c.m.Excluded(rel, isDir)
}

func (c compiled) op(isDir bool) *op {
	if isDir {
		return c.dir
	}
	return c.file
}

// Owner devolve o usuário e o grupo pedidos para rel; "" fica como está. Cada parte vale da última regra que a define.
func (r *Resolver) Owner(rel string, isDir bool) (user, group string) {
	for _, c := range r.owners {
		if c.hit(rel, isDir) {
			user, group = cmp.Or(c.user, user), cmp.Or(c.group, group)
		}
	}
	return user, group
}

// Mode returns the unix mode bits (07777) of rel.
func (r *Resolver) Mode(rel string, isDir bool) uint32 {
	steps := r.Explain(rel, isDir)
	return steps[len(steps)-1].Result
}

// FilesMode é o modo de um arquivo de "files": base 0600, só as regras do usuário (source "rules") valem por cima.
func (r *Resolver) FilesMode(rel string) uint32 {
	steps := r.ExplainFiles(rel)
	return steps[len(steps)-1].Result
}

// FolderMode é o modo de uma pasta de folders: value vale por cima das regras, e um relativo ("g+w") parte delas.
func (r *Resolver) FolderMode(rel, value string) (uint32, error) {
	o, err := parseOp(value)
	if err != nil {
		return 0, err
	}
	return o.apply(r.Mode(rel, true)), nil
}

// ExplainFiles é o Explain de um arquivo de "files", com a base e as regras de FilesMode.
func (r *Resolver) ExplainFiles(rel string) []Step {
	mode := uint32(0o600)
	steps := []Step{{Source: "files", Value: "0600", Result: mode}}
	for _, c := range r.rules {
		if c.source != "rules" || c.file == nil || !c.hit(rel, false) {
			continue
		}
		mode = c.file.apply(mode)
		steps = append(steps, Step{Source: c.source, Pattern: c.pattern, Value: c.file.text, Result: mode})
	}
	return steps
}

// Explain lists defaults followed by each rule that applied, with the running result.
func (r *Resolver) Explain(rel string, isDir bool) []Step {
	mode := r.file
	if isDir {
		mode = r.dir
	}
	steps := []Step{{Source: "defaults", Value: fmt.Sprintf("%04o", mode), Result: mode}}
	for _, c := range r.rules {
		o := c.op(isDir)
		if o == nil || !c.hit(rel, isDir) {
			continue
		}
		mode = o.apply(mode)
		steps = append(steps, Step{Source: c.source, Pattern: c.pattern, Value: o.text, Result: mode})
	}
	return steps
}

func parseOctal(s string) (uint32, error) {
	n, err := strconv.ParseUint(s, 8, 32)
	if len(s) < 3 || strings.Trim(s, "01234567") != "" || err != nil || n > 0o7777 {
		return 0, fmt.Errorf("modo octal inválido %q", s)
	}
	return uint32(n), nil
}

func parseOp(s string) (op, error) {
	if n, err := parseOctal(s); err == nil {
		return op{s, func(uint32) uint32 { return n }}, nil
	}
	var fns []func(uint32) uint32
	for _, clause := range strings.Split(s, ",") {
		i := strings.IndexAny(clause, "+-=")
		if i < 0 || i == len(clause)-1 {
			return op{}, fmt.Errorf("modo inválido %q", s)
		}
		who, sign, perms := clause[:i], clause[i], clause[i+1:]
		if who == "" {
			who = "a"
		}
		var wmask, bits uint32 // wmask: bits owned by who; bits: requested bits
		for _, w := range who {
			switch w {
			case 'u':
				wmask |= 0o4700
			case 'g':
				wmask |= 0o2070
			case 'o':
				wmask |= 0o1007
			case 'a':
				wmask |= 0o7777
			default:
				return op{}, fmt.Errorf("modo inválido %q", s)
			}
		}
		for _, p := range perms {
			switch p {
			case 'r':
				bits |= 0o444
			case 'w':
				bits |= 0o222
			case 'x':
				bits |= 0o111
			case 's':
				bits |= 0o6000
			case 't':
				bits |= 0o1000
			default:
				return op{}, fmt.Errorf("modo inválido %q", s)
			}
		}
		bits &= wmask
		switch sign {
		case '+':
			fns = append(fns, func(m uint32) uint32 { return m | bits })
		case '-':
			fns = append(fns, func(m uint32) uint32 { return m &^ bits })
		default:
			// '=' redefines every bit that who owns, so clear them first.
			fns = append(fns, func(m uint32) uint32 { return m&^wmask | bits })
		}
	}
	return op{s, func(m uint32) uint32 {
		for _, f := range fns {
			m = f(m)
		}
		return m
	}}, nil
}
