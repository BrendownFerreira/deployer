// Package connect abre o transporte certo para cada tipo de alvo do deployer.json.
package connect

import (
	"context"
	"fmt"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/ftp"
	"github.com/BrendownFerreira/deployer/internal/transport/local"
	"github.com/BrendownFerreira/deployer/internal/transport/sftp"
)

// Open devolve o transporte de tg. A raiz do alvo é tg.Path, usada pelo chamador;
// o local ignora raízes e trabalha com caminhos absolutos. acceptNewHost vale só para SFTP.
func Open(ctx context.Context, tg *config.Target, acceptNewHost bool) (transport.Transport, error) {
	switch tg.Type {
	case "local":
		return local.New(tg.Concurrency), nil
	case "sftp":
		return sftp.Dial(ctx, tg, sftp.Options{AcceptNewHost: acceptNewHost, Getenv: tg.Getenv})
	case "ftp":
		return ftp.Dial(ctx, tg, ftp.Options{Getenv: tg.Getenv})
	default:
		return nil, fmt.Errorf("tipo de alvo desconhecido %q", tg.Type)
	}
}
