package local

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// openItem abre a pasta de rel dentro de root e devolve o nome do item nela. Anda componente por componente e
// recusa todo link: o os.Root sozinho segue o que fica dentro da raiz, e entregaria o alvo. A raiz pode ser link.
func openItem(root, rel string) (*os.Root, string, error) {
	rt, err := os.OpenRoot(filepath.FromSlash(root))
	if err != nil {
		return nil, "", err
	}
	parts := strings.Split(rel, "/")
	for k, name := range parts {
		fi, err := rt.Lstat(name)
		if err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			err = fmt.Errorf("%s é um link: o dono não é trocado", strings.Join(parts[:k+1], "/"))
		}
		if err == nil && k == len(parts)-1 {
			return rt, name, nil
		}
		var next *os.Root
		if err == nil {
			next, err = rt.OpenRoot(name)
		}
		rt.Close()
		if err != nil {
			return nil, "", err
		}
		rt = next
		// a pasta aberta tem de ser a vista pelo Lstat, e não o alvo de um link posto entre os dois
		if st, err := rt.Stat("."); err != nil || !os.SameFile(fi, st) {
			rt.Close()
			return nil, "", fmt.Errorf("%s mudou durante a troca: o dono não é trocado", strings.Join(parts[:k+1], "/"))
		}
	}
	return rt, ".", nil // inalcançável: Split devolve ao menos um componente
}
