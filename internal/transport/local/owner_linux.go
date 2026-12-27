package local

import (
	"context"
	"io"
	"io/fs"
	"os"
	"syscall"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

func setOwner(i *transport.Info, fi fs.FileInfo) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		i.UID, i.GID, i.HasOwner = int(st.Uid), int(st.Gid), true
	}
}

// WriteAs: dono e modo vão pelo arquivo aberto (fchown e fchmod).
func (l *local) WriteAs(_ context.Context, p string, r io.Reader, mode uint32, uid, gid int) (refused, err error) {
	return l.write(p, r, mode, func(f *os.File) error { return f.Chown(uid, gid) })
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
