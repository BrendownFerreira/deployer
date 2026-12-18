// Package local é o transporte para uma pasta da própria máquina.
package local

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/Br3n0k/deployer/internal/transport"
)

type local struct{ caps transport.Caps }

// New cria o transporte local. Os caminhos "/" são convertidos por filepath.FromSlash.
func New(concurrency int) transport.Transport {
	return &local{transport.Caps{MTime: true, Chmod: runtime.GOOS != "windows", Parallel: max(concurrency, 1)}}
}

func (l *local) Caps() transport.Caps { return l.caps }

func (l *local) Home(context.Context) (string, error) {
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(h), nil
}

func (l *local) info(rel string, fi fs.FileInfo) transport.Info {
	i := transport.Info{
		Path: rel, Dir: fi.IsDir(), Symlink: fi.Mode()&fs.ModeSymlink != 0,
		Size: fi.Size(), MTime: fi.ModTime(), HasMTime: true,
	}
	if l.caps.Chmod {
		i.Mode, i.HasMode = uint32(fi.Mode().Perm()), true
	}
	return i
}

func (l *local) List(ctx context.Context, root string, prune func(string, bool) bool) ([]transport.Info, error) {
	base := filepath.FromSlash(root)
	if _, err := os.Lstat(base); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var out []transport.Info
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == base {
			return nil
		}
		rel, err := filepath.Rel(base, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if prune != nil && prune(rel, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, l.info(rel, fi))
		return nil
	})
	return out, err
}

func (l *local) Stat(_ context.Context, p string) (transport.Info, error) {
	fi, err := os.Lstat(filepath.FromSlash(p))
	if err != nil {
		return transport.Info{}, err
	}
	return l.info(p, fi), nil
}

func (l *local) Read(_ context.Context, p string) (io.ReadCloser, error) {
	return os.Open(filepath.FromSlash(p))
}

func (l *local) Write(_ context.Context, p string, r io.Reader, mode uint32) (err error) {
	dst := filepath.FromSlash(p)
	tmp := dst + ".deployer-tmp"
	perm := fs.FileMode(0o666) // o umask decide, como o servidor faria
	if mode != 0 {
		perm = fs.FileMode(mode)
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(tmp)
		}
	}()
	if _, err = io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if mode != 0 && l.caps.Chmod {
		if err = os.Chmod(tmp, perm); err != nil { // o umask pode ter tirado bits
			return err
		}
	}
	return os.Rename(tmp, dst)
}

func (l *local) Chmod(_ context.Context, p string, mode uint32) error {
	if !l.caps.Chmod {
		return transport.ErrUnsupported
	}
	return os.Chmod(filepath.FromSlash(p), fs.FileMode(mode))
}

func (l *local) Mkdir(_ context.Context, p string) error {
	return os.MkdirAll(filepath.FromSlash(p), 0o755)
}

func (l *local) Remove(_ context.Context, p string) error { return os.Remove(filepath.FromSlash(p)) }

func (l *local) Close() error { return nil }
