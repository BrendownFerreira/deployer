package local

import (
	"context"
	"io"
	"io/fs"
	"os"
	"strconv"
	"syscall"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

func setOwner(i *transport.Info, fi fs.FileInfo) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		i.UID, i.GID, i.HasOwner = int(st.Uid), int(st.Gid), true
	}
}

// WriteAs: dono e modo vão pelo arquivo aberto (fchown e fchmod), numa pasta aberta sem seguir link.
func (l *local) WriteAs(_ context.Context, root, rel string, r io.Reader, mode uint32, uid, gid int) (refused, err error) {
	return l.writeIn(root, rel, r, mode, func(f *os.File) error { return f.Chown(uid, gid) })
}

// Chown troca o dono a partir da pasta aberta do item (openItem).
func (l *local) Chown(_ context.Context, root, rel string, uid, gid int) error {
	rt, name, err := openItem(root, rel)
	if err != nil {
		return err
	}
	defer rt.Close()
	return rt.Lchown(name, uid, gid)
}

// oPath é o O_PATH do Linux, que o pacote syscall não exporta: abre sem pedir leitura nem escrita.
const oPath = 0x200000

// ChmodIn não usa o Root.Chmod, que segue o link no item (os/root_unix.go, chmodat). O item é aberto com O_PATH e
// O_NOFOLLOW, e o modo vai nele por /proc, como a libc faz sem fchmodat2: serve para um arquivo sem leitura.
// shortcut: exige /proc montado.
func (l *local) ChmodIn(_ context.Context, root, rel string, mode uint32) error {
	rt, name, err := openDir(root, rel)
	if err != nil {
		return err
	}
	defer rt.Close()
	dir, err := rt.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	fd, err := syscall.Openat(int(dir.Fd()), name, oPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return &fs.PathError{Op: "openat", Path: rel, Err: err}
	}
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return &fs.PathError{Op: "fstat", Path: rel, Err: err}
	}
	if st.Mode&syscall.S_IFMT == syscall.S_IFLNK {
		return linkError(rel)
	}
	return os.Chmod("/proc/self/fd/"+strconv.Itoa(fd), transport.FileMode(mode))
}
