package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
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
				return "", nil, errors.New("${...} inválido")
			}
			name := s[i+2 : i+2+end]
			if name == "" || !isNameStart(name[0]) {
				return "", nil, errors.New("${...} inválido")
			}
			for j := 1; j < len(name); j++ {
				if !isNameStart(name[j]) && (name[j] < '0' || name[j] > '9') {
					return "", nil, errors.New("${...} inválido")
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
	one := func(field, s string) (string, []string) {
		out, used, err := expand(s, lookup)
		switch {
		case errors.As(err, &undef):
			if t.err == nil {
				t.err = err
			}
		case err != nil && syntax == nil: // só o nome do campo: o valor pode ser um caminho ou segredo
			syntax = fmt.Errorf("%s: %w", field, err)
		}
		return out, used
	}
	for n, p := range map[string]*string{"host": &t.Host, "user": &t.User, "path": &t.Path, "key": &t.Key,
		"state_dir": &t.StateDir, "passphrase_env": &t.PassphraseEnv, "password_env": &t.PasswordEnv} {
		before := *p
		*p, _ = one(n, *p)
		if before != "" && *p == "" && t.err == nil { // o schema exige não vazio; só o nome do campo, nunca o valor
			t.err = fmt.Errorf("%s vazio depois de ${...}", n)
		}
	}
	if len(t.PortRaw) > 0 { // o schema garante: inteiro 1..65535, ou texto com ${
		var s string
		if json.Unmarshal(t.PortRaw, &s) != nil {
			t.Port, _ = strconv.Atoi(string(t.PortRaw))
		} else if s, _ = one("port", s); t.err == nil {
			if n, err := strconv.Atoi(s); err == nil && n >= 1 && n <= 65535 {
				t.Port = n
			} else { // só o nome do campo, nunca o valor
				t.err = errors.New("port depois de ${...} não é um número de 1 a 65535")
			}
		}
	}
	for i := range t.Exclude {
		t.Exclude[i], _ = one(fmt.Sprintf("exclude[%d]", i), t.Exclude[i])
	}
	for k, v := range t.Files {
		t.Files[k], _ = one(fmt.Sprintf("files[%q]", k), v)
		if v != "" && t.Files[k] == "" && t.err == nil {
			t.err = fmt.Errorf("files[%q] vazio depois de ${...}", k)
		}
	}
	list := func(name string, in []string) []string {
		out := make([]string, len(in))
		for i, cmd := range in {
			var used []string
			out[i], used = one(fmt.Sprintf("%s[%d]", name, i), cmd)
			t.HookSecrets = append(t.HookSecrets, used...)
		}
		return out
	}
	all := func(prefix string, h HookList) HookList {
		return HookList{
			Before: list(prefix+".before", h.Before), After: list(prefix+".after", h.After), Test: list(prefix+".test", h.Test),
			Activated: list(prefix+".activated", h.Activated), Rollback: list(prefix+".rollback", h.Rollback), Undo: list(prefix+".undo", h.Undo),
		}
	}
	t.Run = Hooks{Local: all("hooks.local", t.Hooks.Local), Remote: all("hooks.remote", t.Hooks.Remote)}
	return syntax
}

// VarNames devolve os nomes das variáveis ${NOME} de s, na ordem; "$$" não conta.
func VarNames(s string) ([]string, error) {
	var names []string
	_, _, err := expand(s, func(n string) (string, bool) { names = append(names, n); return "", true })
	return names, err
}
