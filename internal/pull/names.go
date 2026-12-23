// Package pull decide o que trazer do servidor, guarda o que já veio e grava nesta máquina.
// Os nomes que vêm do servidor são entrada não confiável.
package pull

import (
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf16"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

// gitShort: os nomes curtos que o Windows dá a ".git" (GIT~1, GI2837~1).
var gitShort = regexp.MustCompile(`(?i)^gi.*~[0-9]`)

// hfsName tira os pontos que o HFS+ ignora ao comparar nomes (como o is_hfs_dotgit do git): lá, ".g\u200cit" é ".git".
func hfsName(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 0x200c && r <= 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x206a && r <= 0x206f || r == 0xfeff {
			return -1
		}
		return r
	}, s)
}

// tooLong: o limite de um segmento; acima dele o Look erraria e a origem inteira cairia.
// O do macOS depende do disco (255 UTF-16 no HFS+, talvez 255 bytes no APFS): vale o de bytes, que nunca é o maior.
func tooLong(goos, seg string) bool {
	if goos == "windows" {
		return len(utf16.Encode([]rune(seg))) > 255
	}
	return len(seg) > 255
}

// Refuse diz por que o caminho rel (com "/") não pode ser gravado nesta máquina; "" = pode.
func Refuse(rel string) string {
	for _, seg := range strings.Split(rel, "/") {
		bare := hfsName(seg)
		switch {
		case strings.EqualFold(bare, ".git") || gitShort.MatchString(bare):
			return "nome reservado do git"
		case tooLong(runtime.GOOS, seg):
			return "nome comprido demais para este sistema"
		case strings.EqualFold(bare, "HEAD"):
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
// maiúsculas ou nos pontos que o HFS+ ignora: num disco que não diferencia, um cairia por cima do outro.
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
			low := strings.ToLower(hfsName(p))
			if have, ok := first[low]; ok && have != p {
				clash[low] = true
			}
			first[low] = p
		})
	}
	out := map[string]bool{}
	for _, i := range files {
		each(i.Path, func(p string) {
			if clash[strings.ToLower(hfsName(p))] {
				out[i.Path] = true
			}
		})
	}
	return out
}
