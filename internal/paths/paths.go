// Package paths resolve as pastas de dados do usuário (nunca dentro do projeto).
package paths

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// StateDir é a pasta de estado na máquina de origem.
func StateDir() (string, error) {
	switch runtime.GOOS {
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "deployer", "state"), nil
		}
	case "darwin":
		h, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(h, "Library", "Application Support", "deployer", "state"), nil
	default:
		if d := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(d) {
			return filepath.Join(d, "deployer"), nil
		}
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(h, "AppData", "Local", "deployer", "state"), nil
	}
	return filepath.Join(h, ".local", "state", "deployer"), nil
}

func CacheDir() (string, error) {
	d, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "deployer"), nil
}

// Remote diz se usar p levaria o Windows a outra máquina ou dispositivo (\\host\share, \\.\pipe):
// só um stat já conecta ao host. Decide sem tocar em p, seguindo pelo Readlink, que não abre o
// alvo, os links abaixo de base. O volume da própria base não conta: o projeto já está nele.
func Remote(base, p string) bool {
	_, remote := Resolve(base, p)
	return remote
}

// Resolve segue, como Remote, os links de p abaixo de base e devolve o caminho final. Vê também as
// junctions, que o filepath.EvalSymlinks não segue. Fora do Windows devolve p como veio.
func Resolve(base, p string) (final string, remote bool) {
	if runtime.GOOS != "windows" {
		return p, false
	}
	for range 40 { // o mesmo limite de links do sistema
		if strings.HasPrefix(filepath.FromSlash(p), `\??\`) { // o Windows aceita cru; o Abs o confundiria com uma pasta
			return p, true
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return p, true
		}
		vol := filepath.VolumeName(abs)
		if len(vol) > 2 && !strings.EqualFold(vol, filepath.VolumeName(base)) {
			return p, true
		}
		cur, rest := vol+`\`, strings.TrimPrefix(abs[len(vol):], `\`)
		if rel, err := filepath.Rel(base, abs); err == nil && rel != ".." && !strings.HasPrefix(rel, `..\`) {
			if rel == "." { // a própria base pode ser um link do usuário
				return abs, false
			}
			cur, rest = base, rel
		}
		next := follow(cur, rest)
		if next == "" {
			return abs, false
		}
		p = next
	}
	return p, true
}

// follow troca pelo alvo o primeiro link (symlink ou junction) de rest, a partir de cur; "" = nenhum.
func follow(cur, rest string) string {
	sep := string(filepath.Separator)
	parts := strings.Split(rest, sep)
	for i, part := range parts {
		parent := cur
		cur = filepath.Join(cur, part)
		t, err := os.Readlink(cur)
		if err != nil {
			continue // não é link, ou não existe
		}
		if strings.HasPrefix(t, sep) && filepath.VolumeName(t) == "" {
			t = filepath.VolumeName(cur) + t
		} else if !filepath.IsAbs(t) {
			t = filepath.Join(parent, t)
		}
		return filepath.Join(append([]string{t}, parts[i+1:]...)...)
	}
	return ""
}

// Real devolve p absoluto com todos os links seguidos (junctions também) e, na parte que existe, os
// nomes como estão no disco. Aceita p que ainda não existe. Toca em p: só depois da confiança.
func Real(p string) string {
	for range 40 {
		abs, err := filepath.Abs(p)
		if err != nil {
			return p
		}
		p = abs
		root := filepath.VolumeName(p) + string(filepath.Separator)
		next := follow(root, strings.TrimPrefix(p, root))
		if next == "" {
			break
		}
		p = next
	}
	for d, rest := p, ""; ; d, rest = filepath.Dir(d), filepath.Join(filepath.Base(d), rest) {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			return filepath.Join(r, rest)
		}
		if filepath.Dir(d) == d {
			return p
		}
	}
}

// Under diz se child fica em parent (ou é ele) e devolve o caminho relativo. Compara a identidade das
// pastas, não o texto: C:\x, \\?\Volume{guid}\x e \\localhost\C$\x são a mesma.
// Se parent ainda não existe, a identidade é a da pasta existente mais próxima e o resto vai por texto.
func Under(parent, child string) (rel string, ok bool) { return Within(parent)(child) }

// Within é o Under para muitos child de um parent só, que é resolvido uma vez.
func Within(parent string) func(child string) (rel string, ok bool) {
	base, tail := Real(parent), "."
	pi, err := os.Stat(base)
	for ; err != nil; pi, err = os.Stat(base) {
		if filepath.Dir(base) == base {
			return func(string) (string, bool) { return "", false }
		}
		base, tail = filepath.Dir(base), filepath.Join(filepath.Base(base), tail)
	}
	return func(child string) (rel string, ok bool) {
		for d := Real(child); ; d = filepath.Dir(d) {
			if di, err := os.Stat(d); err == nil && os.SameFile(pi, di) {
				rel, err = filepath.Rel(tail, rel)
				if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					return "", false
				}
				return strings.TrimPrefix(rel, "."+string(filepath.Separator)), true
			}
			if filepath.Dir(d) == d {
				return "", false
			}
			rel = filepath.Join(filepath.Base(d), rel)
		}
	}
}

// ExpandHome troca o "~" inicial de p por home; o transporte e a confiança precisam ver o mesmo caminho.
func ExpandHome(p, home string) string {
	if home != "" && (p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)) {
		return filepath.Join(home, p[1:])
	}
	return p
}
