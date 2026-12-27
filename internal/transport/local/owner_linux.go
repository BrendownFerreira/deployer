package local

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

func setOwner(i *transport.Info, fi fs.FileInfo) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		i.UID, i.GID, i.HasOwner = int(st.Uid), int(st.Gid), true
	}
}

// Chown troca o dono; -1 deixa o usuário ou o grupo como está.
func (l *local) Chown(_ context.Context, p string, uid, gid int) error {
	dst := filepath.FromSlash(p)
	fi, err := os.Lstat(dst)
	if err != nil {
		return err
	}
	if isLink(dst, fi) {
		return fmt.Errorf("%s é um link: o dono não é trocado", p)
	}
	return os.Lchown(dst, uid, gid)
}
