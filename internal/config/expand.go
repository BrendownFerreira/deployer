package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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

// expandTarget expande os campos de texto do alvo no lugar e preenche Run e HookSecrets, os do alvo e os
// das origens do pull. Uma variável não definida vai para o dono do campo (só falha quem o usa); erro de
// sintaxe é devolvido. field é o nome de files[destino] no formato do arquivo (Config.FilesField).
func expandTarget(t *Target, env envVars, field func(string) string) error {
	var syntax error
	var undef errUndefined
	push := true // false nas origens: variável delas não impede push nem plan
	fail := func(own *error, err error) {
		if *own == nil {
			*own = err
		}
		if push && t.err == nil {
			t.err = err
		}
	}
	one := func(field, s string, own *error) (string, []string) {
		out, used, err := expand(s, env.lookup)
		switch {
		case errors.As(err, &undef):
			fail(own, env.explain(err))
		case err != nil && syntax == nil: // só o nome do campo: o valor pode ser um caminho ou segredo
			syntax = fmt.Errorf("%s: %w", field, err)
		}
		return out, used
	}
	for n, p := range map[string]*string{"host": &t.Host, "user": &t.User, "path": &t.Path, "key": &t.Key,
		"state_dir": &t.StateDir, "passphrase_env": &t.PassphraseEnv, "password_env": &t.PasswordEnv, "key_file": &t.KeyFile,
		"password": &t.Password, "password_file": &t.PasswordFile, "passphrase": &t.Passphrase, "passphrase_file": &t.PassphraseFile} {
		before := *p
		*p, _ = one(n, *p, &t.connErr)
		if *p == "" && (n == "key" || n == "key_file" || n == "password_file" || n == "passphrase_file") && before != "" {
			t.lost = append(t.lost, lostPath{n, before})
		}
		if before != "" && *p == "" { // o schema exige não vazio; só o nome do campo, nunca o valor
			fail(&t.connErr, fmt.Errorf("%s vazio depois de ${...}", n))
			if n == "host" || n == "user" || n == "path" || n == "state_dir" {
				t.missing(n, before, env)
			}
		}
	}
	if len(t.PortRaw) > 0 { // o schema garante: inteiro 1..65535, ou texto com ${
		var s string
		if json.Unmarshal(t.PortRaw, &s) != nil {
			var n float64 // 22e2 e 22.0 também são inteiros para o schema, e Atoi os recusaria
			_ = json.Unmarshal(t.PortRaw, &n)
			t.Port = whole(n)
		} else {
			raw := s
			s, _ = one("port", s, &t.connErr) // lida também com outro campo em falta: faz parte do destino
			if n, err := strconv.Atoi(s); err == nil && n >= 1 && n <= 65535 {
				t.Port = n
			} else { // só o nome do campo, nunca o valor
				fail(&t.connErr, errors.New("port depois de ${...} não é um número de 1 a 65535"))
				t.missing("port", raw, env)
			}
		}
	}
	for i := range t.Exclude {
		t.Exclude[i], _ = one(fmt.Sprintf("exclude[%d]", i), t.Exclude[i], &t.excErr)
	}
	t.FilesRaw = maps.Clone(t.Files)
	for k, v := range t.Files {
		t.Files[k], _ = one(field(k), v, &t.filesErr)
		if v != "" && t.Files[k] == "" {
			fail(&t.filesErr, fmt.Errorf("%s vazio depois de ${...}", field(k)))
			t.lost = append(t.lost, lostPath{"send_as", v})
		}
	}
	hooks := func(prefix string, h Hooks, own *error, secrets *[]string) Hooks {
		list := func(name string, in []string) []string {
			out := make([]string, len(in))
			for i, cmd := range in {
				var used []string
				out[i], used = one(fmt.Sprintf("%s%s[%d]", prefix, name, i), cmd, own)
				*secrets = append(*secrets, used...)
			}
			return out
		}
		return Hooks{
			Local:  HookList{Before: list("hooks.local.before", h.Local.Before), After: list("hooks.local.after", h.Local.After)},
			Remote: HookList{Before: list("hooks.remote.before", h.Remote.Before), After: list("hooks.remote.after", h.Remote.After)},
		}
	}
	t.Run = hooks("", t.Hooks, &t.err, &t.HookSecrets)
	push = false
	for n, s := range t.Pull {
		s.Run = hooks("pull."+n+".", s.Hooks, &s.err, &s.HookSecrets)
		if s.err != nil {
			s.err = fmt.Errorf("%w: alvo %q: origem %q: %v", ErrConfig, t.Name, n, s.err)
		}
	}
	return syntax
}

// missing anota em Missing a variável que deixou field sem valor: a primeira não definida; todas definidas, todas.
func (t *Target) missing(field, raw string, env envVars) {
	names, _ := VarNames(raw)
	v := strings.Join(names, "}, ${")
	for _, n := range names {
		if _, ok := env.lookup(n); !ok {
			v = n
			break
		}
	}
	if t.Missing == nil {
		t.Missing = map[string]string{}
	}
	t.Missing[field] = "${" + v + "}"
}

// VarNames devolve os nomes das variáveis ${NOME} de s, na ordem; "$$" não conta.
func VarNames(s string) ([]string, error) {
	var names []string
	_, _, err := expand(s, func(n string) (string, bool) { names = append(names, n); return "", true })
	return names, err
}
