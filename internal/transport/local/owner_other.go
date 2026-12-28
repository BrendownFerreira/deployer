//go:build !linux

package local

import (
	"io/fs"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

// Fora do Linux o destino local não tem dono: permissions.owner é recusado antes (config).
func setOwner(*transport.Info, fs.FileInfo) {}
