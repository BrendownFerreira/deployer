package config

import (
	"errors"
	"fmt"
	"strings"
)

type errUndefined struct{ name string }

func (e errUndefined) Error() string {
	return fmt.Sprintf("variável de ambiente %s não definida", e.name)
}

func isNameStart(c byte) bool { return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' }

// expand troca ${NOME} pelo valor de lookup. "$$" vira "$"; "$" seguido de outra coisa fica literal.
// used traz os valores expandidos (para o filtro de segredos dos hooks).
func expand(s string, lookup func(string) (string, bool)) (out string, used []string, err error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '$' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		switch s[i+1] {
		case '$':
			b.WriteByte('$')
			i++
		case '{':
			end := strings.IndexByte(s[i+2:], '}')
			if end < 0 {
				return "", nil, fmt.Errorf("${...} inválido em %q", s)
			}
			name := s[i+2 : i+2+end]
			if name == "" || !isNameStart(name[0]) {
				return "", nil, fmt.Errorf("${...} inválido em %q", s)
			}
			for j := 1; j < len(name); j++ {
				if !isNameStart(name[j]) && (name[j] < '0' || name[j] > '9') {
					return "", nil, fmt.Errorf("${...} inválido em %q", s)
				}
			}
			v, ok := lookup(name)
			if !ok {
				return "", nil, errUndefined{name}
			}
			b.WriteString(v)
			used = append(used, v)
			i += 2 + end
		default:
			b.WriteByte('$')
		}
	}
	return b.String(), used, nil
}

// expandTarget expande os campos de texto do alvo no lugar e preenche Run e HookSecrets. Uma variável
// não definida vai para t.err (só falha quem usa o alvo); erro de sintaxe é devolvido.
func expandTarget(t *Target, lookup func(string) (string, bool)) error {
	var syntax error
	var undef errUndefined
	one := func(s string) (string, []string) {
		out, used, err := expand(s, lookup)
		switch {
		case errors.As(err, &undef):
			if t.err == nil {
				t.err = err
			}
		case err != nil && syntax == nil:
			syntax = err
		}
		return out, used
	}
	for _, p := range []*string{&t.Host, &t.User, &t.Path, &t.Key, &t.StateDir, &t.PassphraseEnv, &t.PasswordEnv} {
		*p, _ = one(*p)
	}
	for i := range t.Exclude {
		t.Exclude[i], _ = one(t.Exclude[i])
	}
	for k, v := range t.Files {
		t.Files[k], _ = one(v)
	}
	list := func(in []string) []string {
		out := make([]string, len(in))
		for i, cmd := range in {
			var used []string
			out[i], used = one(cmd)
			t.HookSecrets = append(t.HookSecrets, used...)
		}
		return out
	}
	t.Run = Hooks{
		Local:  HookList{Before: list(t.Hooks.Local.Before), After: list(t.Hooks.Local.After)},
		Remote: HookList{Before: list(t.Hooks.Remote.Before), After: list(t.Hooks.Remote.After)},
	}
	return syntax
}
