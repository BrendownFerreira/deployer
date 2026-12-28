package pull

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"syscall"

	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/local"
)

var (
	// ErrLocalChanged: o arquivo daqui mudou, ou apareceu, depois que o plano o mediu.
	ErrLocalChanged = errors.New("o arquivo local mudou desde o plano; mova ou apague o arquivo local e rode de novo")
	// ErrDiffers: um verify que baixou conteúdo diferente do local.
	ErrDiffers = errors.New("o conteúdo local é diferente do que está no servidor; para trocar pelo do servidor, rode de novo com --force e a origem escrita na linha")
)

// Dest é a pasta onde uma origem grava. Tudo passa por um os.Root: um link que sai dela, ou uma
// junction do Windows, é recusado pelo sistema.
type Dest struct {
	root     *os.Root
	compared func() // só nos testes: roda entre a comparação e o rename
}

// OpenDest cria (0700) e abre a pasta dir, relativa à pasta do projeto e com "/"; "." é a própria.
func OpenDest(project, dir string) (*Dest, error) {
	p, err := os.OpenRoot(project)
	if err != nil {
		return nil, err
	}
	defer p.Close()
	l := filepath.FromSlash(dir)
	if err := p.MkdirAll(l, 0o700); err != nil {
		return nil, err
	}
	r, err := p.OpenRoot(l)
	if err != nil {
		return nil, err
	}
	return &Dest{root: r}, nil
}

func (d *Dest) Close() error { return d.root.Close() }

// Got é o que ficou gravado: o que o registro guarda do lado de cá.
type Got struct {
	Local fs.FileInfo
	Same  bool // verify: o local já era igual e não foi tocado
	Grew  bool
}

// Get baixa it de from para um temporário e o põe em name (relativo ao destino, com "/").
func (d *Dest) Get(ctx context.Context, t transport.Transport, from, name string, it Item) (g Got, err error) {
	l, err := filepath.Localize(name)
	if err != nil {
		return g, err
	}
	dir := filepath.Dir(l)
	if err := d.root.MkdirAll(dir, 0o700); err != nil {
		return g, err
	}
	var rnd [8]byte
	rand.Read(rnd[:])
	// sem o nome do arquivo, que pode já estar no limite de tamanho; transport.IsTemp o reconhece
	tmp := filepath.Join(dir, "pull."+hex.EncodeToString(rnd[:])+".deployer-tmp")
	f, err := d.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return g, err
	}
	moved := false
	defer func() {
		if !moved {
			local.Patient(func() error { return d.root.Remove(tmp) })
		}
	}()
	g.Grew, err = t.Fetch(ctx, from, it.Remote, f)
	if err == nil {
		if err = f.Sync(); err != nil {
			err = fmt.Errorf("%w: %w", transport.ErrSink, err)
		}
	}
	if cerr := f.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("%w: %w", transport.ErrSink, cerr)
	}
	if err != nil {
		return g, err
	}
	if it.Action == Verify {
		g.Same, err = d.equal(tmp, l)
		switch {
		case errors.Is(err, fs.ErrNotExist): // o local sumiu durante a cópia: não há o que perder
			it.Local = nil // o que voltar antes do rename não foi comparado
		case err != nil:
			return g, err
		case g.Same:
			g.Local = it.Local
			return g, d.untouched(l, it.Local)
		case !it.Force:
			return g, ErrDiffers
		}
	}
	if d.compared != nil {
		d.compared()
	}
	if g.Local, err = d.root.Lstat(tmp); err != nil {
		return g, err
	}
	// No Windows o rename é negado justamente enquanto alguém grava o arquivo: confere em cada tentativa.
	err = local.Patient(func() error {
		if err := d.untouched(l, it.Local); err != nil {
			return err
		}
		return d.root.Rename(tmp, l)
	})
	moved = err == nil
	return g, err
}

// untouched confere que l segue como o plano o mediu. Se sumiu, não há o que perder.
func (d *Dest) untouched(l string, seen fs.FileInfo) error {
	now, err := d.root.Lstat(l)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case seen == nil || !now.Mode().IsRegular() || now.Size() != seen.Size() || !now.ModTime().Equal(seen.ModTime()):
		return ErrLocalChanged
	}
	return nil
}

func (d *Dest) equal(a, b string) (bool, error) {
	fa, err := d.root.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := d.root.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()
	ba, bb := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		na, ea := io.ReadFull(fa, ba)
		nb, eb := io.ReadFull(fb, bb)
		if !bytes.Equal(ba[:na], bb[:nb]) {
			return false, nil
		}
		if ea != nil || eb != nil {
			for _, e := range []error{ea, eb} {
				if e != io.EOF && e != io.ErrUnexpectedEOF {
					return false, e
				}
			}
			return true, nil
		}
	}
}

// Look mede name sem criar nada: nil, nil quando não existe.
func Look(project *os.Root, to, rel string) (fs.FileInfo, error) {
	l, err := filepath.Localize(path.Join(to, rel))
	if err != nil {
		return nil, err
	}
	fi, err := project.Lstat(l)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) { // ENOTDIR: há um arquivo no lugar de uma pasta
		return nil, nil
	}
	return fi, err
}
