package local

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

// openDir abre a pasta de rel dentro de root e devolve o nome do último componente, que não é consultado. Anda
// pasta por pasta e recusa todo link: o os.Root sozinho segue o que fica dentro da raiz. A raiz pode ser link.
func openDir(root, rel string) (*os.Root, string, error) {
	rt, err := os.OpenRoot(filepath.FromSlash(root))
	if err != nil {
		return nil, "", err
	}
	parts := strings.Split(rel, "/")
	for k, name := range parts[:len(parts)-1] {
		fi, err := rt.Lstat(name)
		if err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			err = linkError(strings.Join(parts[:k+1], "/"))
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
			return nil, "", fmt.Errorf("%s mudou durante o push", strings.Join(parts[:k+1], "/"))
		}
	}
	return rt, parts[len(parts)-1], nil
}

func linkError(rel string) error { return fmt.Errorf("%s é um link, e não é seguido", rel) }

// openItem é o openDir que exige o item, e que ele não seja link.
func openItem(root, rel string) (*os.Root, string, error) {
	rt, name, err := openDir(root, rel)
	if err != nil {
		return nil, "", err
	}
	fi, err := rt.Lstat(name)
	if err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		err = linkError(rel)
	}
	if err != nil {
		rt.Close()
		return nil, "", err
	}
	return rt, name, nil
}

// writeIn é o write pela pasta aberta (openDir): temporário, dono, modo e renomeação não passam pelo caminho.
func (l *local) writeIn(root, rel string, r io.Reader, mode uint32, chown func(*os.File) error) (refused, err error) {
	if err := refuse(rel); err != nil {
		return nil, err
	}
	rt, name, err := openDir(root, rel)
	if err != nil {
		return nil, err
	}
	defer rt.Close()
	tmp := transport.TempName(name)
	f, err := rt.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			rt.Remove(tmp)
		}
	}()
	if refused, err = l.fill(f, r, mode, chown); err != nil {
		return nil, err
	}
	return refused, Patient(func() error { return rt.Rename(tmp, name) })
}
