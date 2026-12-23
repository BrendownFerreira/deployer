// Package pull decide o que trazer do servidor, guarda o que já veio e grava nesta máquina.
// Os nomes que vêm do servidor são entrada não confiável.
package pull

import (
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

// gitShort: os nomes curtos que o Windows dá a ".git" (GIT~1, GI2837~1).
var gitShort = regexp.MustCompile(`(?i)^gi.*~[0-9]`)

// Refuse diz por que o caminho rel (com "/") não pode ser gravado nesta máquina; "" = pode.
func Refuse(rel string) string {
	for _, seg := range strings.Split(rel, "/") {
		switch {
		case strings.EqualFold(seg, ".git") || gitShort.MatchString(seg):
			return "nome reservado do git"
		case strings.EqualFold(seg, "HEAD"):
			return "com um arquivo HEAD, o git trataria a pasta como repositório"
		case runtime.GOOS == "windows" && strings.TrimRight(seg, ". ") != seg:
			return "nome terminado em ponto ou espaço"
		// filepath.Localize deixa passar estes, e o Windows não os grava.
		case runtime.GOOS == "windows" && strings.ContainsFunc(seg, func(r rune) bool { return r < ' ' || strings.ContainsRune(`<>"|?*`, r) }):
			return "nome inválido neste sistema"
		}
	}
	if _, err := filepath.Localize(rel); err != nil {
		return "nome inválido neste sistema"
	}
	return ""
}

// CaseClashes devolve os arquivos de files em que alguma parte do caminho só difere de outra em
// maiúsculas: num disco que não diferencia, um cairia por cima do outro.
// shortcut: strings.ToLower não é a tabela exata do NTFS; o par que escapar vira conflito na gravação.
func CaseClashes(files []transport.Info) map[string]bool {
	first := map[string]string{} // minúsculas -> como apareceu
	clash := map[string]bool{}   // minúsculas com mais de uma forma
	each := func(p string, f func(prefix string)) {
		for i := 0; i <= len(p); i++ {
			if i == len(p) || p[i] == '/' {
				f(p[:i])
			}
		}
	}
	for _, i := range files {
		each(i.Path, func(p string) {
			low := strings.ToLower(p)
			if have, ok := first[low]; ok && have != p {
				clash[low] = true
			}
			first[low] = p
		})
	}
	out := map[string]bool{}
	for _, i := range files {
		each(i.Path, func(p string) {
			if clash[strings.ToLower(p)] {
				out[i.Path] = true
			}
		})
	}
	return out
}
