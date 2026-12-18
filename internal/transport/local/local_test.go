package local

import (
	"path/filepath"
	"testing"

	"github.com/Br3n0k/deployer/internal/transport"
	"github.com/Br3n0k/deployer/internal/transport/contract"
)

func TestContract(t *testing.T) {
	contract.Run(t, func(t *testing.T) (transport.Transport, string) {
		return New(1), filepath.ToSlash(t.TempDir())
	})
}
