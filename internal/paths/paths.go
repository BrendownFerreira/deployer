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
			cur, rest = base, rel
		}
		next := ""
		parts := strings.Split(rest, `\`)
		for i, part := range parts {
			parent := cur
			cur = filepath.Join(cur, part)
			t, err := os.Readlink(cur)
			if err != nil {
				continue // não é link, ou não existe
			}
			if strings.HasPrefix(t, `\`) && filepath.VolumeName(t) == "" {
				t = vol + t
			} else if !filepath.IsAbs(t) {
				t = filepath.Join(parent, t)
			}
			next = filepath.Join(append([]string{t}, parts[i+1:]...)...)
			break
		}
		if next == "" {
			return abs, false
		}
		p = next
	}
	return p, true
}
