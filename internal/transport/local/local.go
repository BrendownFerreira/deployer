// Package local é o transporte para uma pasta da própria máquina.
package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BrendownFerreira/deployer/internal/transport"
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

// isLink inclui a junction do Windows, que o Go marca só como irregular. Um arquivo do OneDrive também é
// irregular e não é link: só o que leva a uma pasta (ou a lugar nenhum) conta.
func isLink(p string, fi fs.FileInfo) bool {
	if fi.Mode()&fs.ModeSymlink != 0 {
		return true
	}
	if fi.Mode()&fs.ModeIrregular == 0 || fi.IsDir() {
		return false
	}
	to, err := os.Stat(p)
	return err != nil || to.IsDir()
}

func (l *local) info(p, rel string, fi fs.FileInfo) transport.Info {
	link := isLink(p, fi)
	i := transport.Info{
		Path: rel, Dir: fi.IsDir(), Symlink: link,
		Special: transport.IsSpecial(fi.Mode()) && (link || fi.Mode().Type() != fs.ModeIrregular), // OneDrive é arquivo comum
		Size:    fi.Size(), MTime: fi.ModTime(), HasMTime: true,
	}
	setOwner(&i, fi)
	if l.caps.Chmod {
		i.Mode, i.HasMode = transport.UnixMode(fi.Mode()), true
	}
	return i
}

func (l *local) List(ctx context.Context, root string, prune func(string, bool) bool) ([]transport.Info, error) {
	base := filepath.FromSlash(root)
	if _, err := os.Lstat(base); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if fi, err := os.Stat(base); err == nil && fi.IsDir() {
		base += string(filepath.Separator) // segue a raiz quando ela é um link: sem isto a listagem sai vazia
	}
	var out []transport.Info
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if p != base && errors.Is(err, fs.ErrNotExist) {
			return nil // a pasta sumiu antes de ser lida
		}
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
		// No Windows vem com a leitura da pasta: não custa uma ida ao disco, ou à rede, por arquivo. Ver Refresh.
		fi, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil // sumiu entre a listagem e a consulta
		}
		if err != nil {
			return err
		}
		out = append(out, l.info(p, rel, fi))
		if d.IsDir() && refuse(d.Name()) != nil { // percorrer por este nome cairia na pasta vizinha
			return filepath.SkipDir
		}
		return nil
	})
	if err == nil {
		_, err = os.Lstat(base) // a origem inteira pode ter sumido no meio: parcial não é sucesso
	}
	return out, err
}

// Refresh consulta de novo cada entrada de infos, listada em root, e tira as que sumiram: no Windows os dados
// que vêm com a pasta atrasam enquanto outro programa mantém o arquivo aberto. Nos outros o List já consultou.
func (l *local) Refresh(ctx context.Context, root string, infos []transport.Info) ([]transport.Info, error) {
	if runtime.GOOS != "windows" {
		return infos, ctx.Err()
	}
	base := filepath.FromSlash(root)
	out, errs := slices.Clone(infos), make([]error, len(infos))
	var wg sync.WaitGroup
	for w := range l.caps.Parallel {
		wg.Go(func() {
			for n := w; n < len(out) && ctx.Err() == nil; n += l.caps.Parallel {
				rel := out[n].Path
				if refuse(rel) != nil { // por este caminho viria o vizinho, ou nada: fica o que veio com a pasta
					continue
				}
				p := filepath.Join(base, filepath.FromSlash(rel))
				fi, err := os.Lstat(p)
				if errs[n] = err; err == nil {
					out[n] = l.info(p, rel, fi)
				}
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := os.Stat(base); err != nil { // Stat: base pode ser um link. Sumiu a origem inteira, e não cada arquivo
		return nil, err
	}
	kept := out[:0]
	for n, i := range out {
		switch err := errs[n]; {
		case err == nil:
			kept = append(kept, i)
		case !errors.Is(err, fs.ErrNotExist):
			return nil, err
		}
	}
	return kept, nil
}

// absent: no Linux, um caminho por dentro de um arquivo dá ENOTDIR; no Windows e no SFTP, é só ausente.
func absent(err error) error {
	if errors.Is(err, syscall.ENOTDIR) {
		return fmt.Errorf("%w: %w", fs.ErrNotExist, err)
	}
	return err
}

func (l *local) Stat(_ context.Context, p string) (transport.Info, error) {
	fi, err := os.Lstat(filepath.FromSlash(p))
	if err != nil {
		return transport.Info{}, absent(err)
	}
	return l.info(filepath.FromSlash(p), p, fi), nil
}

func (l *local) Follow(_ context.Context, p string) (transport.Info, error) {
	fi, err := os.Stat(filepath.FromSlash(p))
	if err != nil {
		return transport.Info{}, absent(err)
	}
	return l.info(filepath.FromSlash(p), p, fi), nil
}

// Fetch faz uma tentativa só: numa pasta desta máquina não há conexão para cair.
func (l *local) Fetch(ctx context.Context, p string, want transport.Info, dst transport.Sink) (bool, error) {
	w, err := transport.NewCapped(ctx, dst, want.Size)
	if err != nil {
		return false, err
	}
	f, err := os.Open(filepath.FromSlash(p))
	if err != nil {
		return false, err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return w.Settle(want, err, func() (transport.Info, error) { return l.Follow(ctx, p) })
}

func (l *local) Read(_ context.Context, p string) (io.ReadCloser, error) {
	return os.Open(filepath.FromSlash(p))
}

// refuse barra o que grava ou apaga por um nome terminado em ponto ou espaço: o Windows os tira do caminho,
// e o atingido seria o vizinho sem eles. O Chmod não passa aqui: no Windows ele não faz nada.
func refuse(p string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	for _, seg := range strings.Split(filepath.ToSlash(p), "/") {
		if seg != "." && seg != ".." && strings.TrimRight(seg, ". ") != seg {
			return fmt.Errorf("nome terminado em ponto ou espaço: %q; o Windows o confunde com outro arquivo", seg)
		}
	}
	return nil
}

func (l *local) Write(_ context.Context, p string, r io.Reader, mode uint32) error {
	_, err := l.write(p, r, mode, nil)
	return err
}

func (l *local) write(p string, r io.Reader, mode uint32, chown func(*os.File) error) (refused, err error) {
	if err := refuse(p); err != nil {
		return nil, err
	}
	dst := filepath.FromSlash(p)
	// CreateTemp usa O_EXCL: um symlink plantado no nome do temporário não redireciona a escrita.
	f, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".*.deployer-tmp")
	if err != nil {
		return nil, err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			os.Remove(tmp)
		}
	}()
	if refused, err = l.fill(f, r, mode, chown); err != nil {
		return nil, err
	}
	return refused, Patient(func() error { return os.Rename(tmp, dst) })
}

// fill grava r no temporário aberto e o fecha. chown, se houver, troca o dono antes do modo; recusado, o arquivo
// fica sem setuid e setgid.
func (l *local) fill(f *os.File, r io.Reader, mode uint32, chown func(*os.File) error) (refused, err error) {
	defer func() {
		if err != nil {
			f.Close()
		}
	}()
	if _, err = io.Copy(f, r); err != nil {
		return nil, err
	}
	if chown != nil {
		refused = chown(f)
	}
	if l.caps.Chmod {
		perm := fs.FileMode(0o644) // mode 0 = padrão
		if mode != 0 {
			perm = transport.FileMode(mode)
		}
		if refused != nil {
			perm &^= fs.ModeSetuid | fs.ModeSetgid
		}
		if err = f.Chmod(perm); err != nil {
			return nil, err
		}
	}
	return refused, f.Close()
}

// Patient repete op por até 300 ms no Windows, onde um antivírus, outro leitor ou um arquivo ainda
// sendo apagado causa por um instante "acesso negado" ou "em uso" (32, ERROR_SHARING_VIOLATION).
func Patient(op func() error) (err error) {
	for try := 0; ; try++ {
		if err = op(); err == nil || try == 10 || runtime.GOOS != "windows" ||
			!errors.Is(err, fs.ErrPermission) && !errors.Is(err, syscall.Errno(32)) {
			return err
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func (l *local) Chmod(_ context.Context, p string, mode uint32) error {
	if !l.caps.Chmod {
		return transport.ErrUnsupported
	}
	return os.Chmod(filepath.FromSlash(p), transport.FileMode(mode))
}

func (l *local) Mkdir(_ context.Context, p string) error {
	if err := refuse(p); err != nil {
		return err
	}
	return os.MkdirAll(filepath.FromSlash(p), 0o755)
}

func (l *local) Remove(_ context.Context, p string) error {
	if err := refuse(p); err != nil {
		return err
	}
	return os.Remove(filepath.FromSlash(p))
}

func (l *local) Link(_ context.Context, to, p string) error {
	if err := refuse(p); err != nil {
		return err
	}
	dst := filepath.FromSlash(p)
	fi, err := os.Lstat(dst)
	if err == nil && !isLink(dst, fi) {
		return fmt.Errorf("%w: %s", fs.ErrExist, p)
	}
	tmp := transport.TempName(dst)
	if serr := os.Symlink(filepath.FromSlash(to), tmp); serr != nil {
		return serr
	}
	old := ""
	if err == nil && runtime.GOOS == "windows" { // lá o Rename não substitui um link para pasta
		if old, err = os.Readlink(dst); err == nil {
			err = os.Remove(dst)
		}
		if err != nil {
			os.Remove(tmp)
			return err
		}
	}
	if err = Patient(func() error { return os.Rename(tmp, dst) }); err != nil {
		os.Remove(tmp)
		if old != "" {
			err = errors.Join(err, os.Symlink(old, dst))
		}
	}
	return err
}

func (l *local) Readlink(_ context.Context, p string) (string, error) {
	to, err := os.Readlink(filepath.FromSlash(p))
	return filepath.ToSlash(to), err
}

func (l *local) Rename(_ context.Context, from, to string) error {
	if err := errors.Join(refuse(from), refuse(to)); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.FromSlash(to)); err == nil {
		return fmt.Errorf("%w: %s", fs.ErrExist, to)
	}
	return Patient(func() error { return os.Rename(filepath.FromSlash(from), filepath.FromSlash(to)) })
}

func (l *local) Close() error { return nil }

func (l *local) Create(_ context.Context, p string, data []byte) error {
	if err := refuse(p); err != nil {
		return err
	}
	dst := filepath.FromSlash(p)
	var f *os.File
	err := Patient(func() (err error) {
		f, err = os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		return err
	})
	if err != nil {
		return err // já é fs.ErrExist quando o arquivo existe
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
	}
	return err
}

func (l *local) Rewrite(_ context.Context, p string, data []byte, check func([]byte) bool) error {
	if err := refuse(p); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.FromSlash(p), os.O_RDWR, 0)
	if err != nil {
		return err
	}
	cur, err := io.ReadAll(f)
	if err == nil && !check(cur) {
		err = transport.ErrChanged
	}
	if err == nil {
		_, err = f.WriteAt(data, 0)
	}
	return errors.Join(err, f.Close())
}
