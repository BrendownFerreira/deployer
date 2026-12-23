package sftp

import (
	"context"
	"io"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// E2E sobe o servidor em memória para os testes do pacote sftp_test, que pode importar a cli, e devolve o
// Connect de cli.Env. onExec atende os hooks remotos.
func E2E(t *testing.T, onExec func(cmd string, stdout io.Writer) int) func(context.Context, *config.Target, bool) (transport.Transport, error) {
	s := startServer(t, srvOpts{password: "pw", onExec: onExec})
	op, _ := env(t, s, map[string]string{"PW": "pw"})
	return func(ctx context.Context, tg *config.Target, _ bool) (transport.Transport, error) {
		tg.Host, tg.Port, tg.PasswordEnv = "127.0.0.1", s.port, "PW"
		return Dial(ctx, tg, op)
	}
}
