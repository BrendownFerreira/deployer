// Package envfile confere e monta um arquivo .env contra um molde. Só devolve nomes de chaves
// para exibição; valores nunca entram em mensagens.
package envfile

import (
	"crypto/rand"
	"encoding/base64"
	"regexp"
	"slices"
	"strings"
)

var keyRe = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=`)

type file struct {
	lines []string
	order []string          // chaves, na ordem, sem repetir
	last  map[string]string // chave -> última linha (como no phpdotenv)
	dup   []string
}

func parse(data []byte) file {
	f := file{last: map[string]string{}}
	f.lines = strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "\n")
	for _, l := range f.lines {
		m := keyRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		if _, ok := f.last[m[1]]; !ok {
			f.order = append(f.order, m[1])
		} else if !slices.Contains(f.dup, m[1]) {
			f.dup = append(f.dup, m[1])
		}
		f.last[m[1]] = l
	}
	return f
}

func value(line string) string {
	_, v, _ := strings.Cut(line, "=")
	return strings.TrimSpace(v)
}

// Check compara só os nomes: o que falta, sobra ou se repete em env.
func Check(template, env []byte) (missing, extra, dup []string) {
	t, e := parse(template), parse(env)
	for _, k := range t.order {
		if _, ok := e.last[k]; !ok {
			missing = append(missing, k)
		}
	}
	for _, k := range e.order {
		if _, ok := t.last[k]; !ok {
			extra = append(extra, k)
		}
	}
	return missing, extra, e.dup
}

// Plan é o que a montagem mudaria (só nomes).
type Plan struct{ Added, Changed, Removed []string }

func (p Plan) Empty() bool { return len(p.Added)+len(p.Changed)+len(p.Removed) == 0 }

// Merge monta o arquivo pelo molde: chave em keep fica com o valor do servidor; chave preenchida no
// molde vale o molde; vazia no molde vale local (se preenchida), senão o servidor. Chave que só o
// servidor tem sai. Comentários e a ordem são os do molde.
func Merge(template, server, local []byte, keep []string) ([]byte, Plan) {
	t, s, l := parse(template), parse(server), parse(local)
	var b strings.Builder
	for _, line := range t.lines {
		m := keyRe.FindStringSubmatch(line)
		if m == nil {
			b.WriteString(line + "\n")
			continue
		}
		k := m[1]
		sl, onServer := s.last[k]
		switch {
		case slices.Contains(keep, k):
			if onServer {
				line = sl
			}
		case value(line) != "":
		case value(l.last[k]) != "":
			line = l.last[k]
		case onServer:
			line = sl
		}
		b.WriteString(line + "\n")
	}
	next := []byte(b.String())
	n := parse(next)
	var p Plan
	for _, k := range t.order {
		switch old, ok := s.last[k]; {
		case !ok:
			p.Added = append(p.Added, k)
		case old != n.last[k]:
			p.Changed = append(p.Changed, k)
		}
	}
	for _, k := range s.order {
		if _, ok := t.last[k]; !ok {
			p.Removed = append(p.Removed, k)
		}
	}
	return next, p
}

// Generate monta o primeiro arquivo: o molde com um valor aleatório "base64:<32 bytes>" (o formato
// da APP_KEY do Laravel) em cada chave de generate. ok=false se alguma não está no molde.
func Generate(template []byte, generate []string) (out []byte, ok bool, err error) {
	t := parse(template)
	for _, k := range generate {
		if _, found := t.last[k]; !found {
			return nil, false, nil
		}
	}
	var b strings.Builder
	for _, line := range t.lines {
		if m := keyRe.FindStringSubmatch(line); m != nil && slices.Contains(generate, m[1]) {
			raw := make([]byte, 32)
			if _, err := rand.Read(raw); err != nil {
				return nil, false, err
			}
			line = m[1] + "=base64:" + base64.StdEncoding.EncodeToString(raw)
		}
		b.WriteString(line + "\n")
	}
	return []byte(b.String()), true, nil
}
