// Package transport define o contrato que todo destino (local, SFTP, FTP) cumpre.
// Os caminhos de transporte usam sempre "/", em qualquer sistema.
package transport

import (
	"context"
	"errors"
	"io"
	"path"
	"time"
)

// Info descreve uma entrada listada ou consultada.
type Info struct {
	Path         string // relativo à raiz listada, com "/"
	Dir, Symlink bool
	Size         int64
	MTime        time.Time
	HasMTime     bool
	Mode         uint32
	HasMode      bool
}

// Caps declara o que o transporte sabe fazer.
type Caps struct {
	MTime, Chmod bool
	Parallel     int
}

type Transport interface {
	Caps() Caps
	// Home devolve a pasta do usuário no destino; ErrUnsupported quando não há.
	Home(ctx context.Context) (string, error)
	// List lista root recursivamente. Root ausente devolve vazio, sem erro.
	// prune devolve true para entradas (e, no caso de pasta, todo o conteúdo) a omitir.
	List(ctx context.Context, root string, prune func(rel string, dir bool) bool) ([]Info, error)
	// Stat devolve fs.ErrNotExist (via errors.Is) quando p não existe.
	Stat(ctx context.Context, p string) (Info, error)
	Read(ctx context.Context, p string) (io.ReadCloser, error)
	// Write é atômico: grava p+".deployer-tmp" e renomeia. mode 0 = padrão do servidor.
	// A pasta pai precisa existir (use Mkdir antes).
	Write(ctx context.Context, p string, r io.Reader, mode uint32) error
	Chmod(ctx context.Context, p string, mode uint32) error // ErrUnsupported quando não há
	Mkdir(ctx context.Context, p string) error              // como MkdirAll
	Remove(ctx context.Context, p string) error             // arquivo, symlink ou pasta vazia
	Close() error
}

var ErrUnsupported = errors.New("unsupported")

// Join une elementos de caminho de transporte (sempre "/").
func Join(elem ...string) string { return path.Join(elem...) }
