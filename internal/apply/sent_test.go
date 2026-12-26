package apply

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/plan"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// retry lê metade, volta ao começo e lê tudo, como o SFTP depois de uma queda; "ruim.txt" falha no meio.
type retry struct{ transport.Transport }

func (t retry) Write(ctx context.Context, p string, r io.Reader, mode uint32) error {
	if _, err := io.CopyN(io.Discard, r, 3); err != nil {
		return err
	}
	if p[len(p)-8:] == "ruim.txt" {
		return errors.New("caiu")
	}
	if _, err := r.(io.Seeker).Seek(0, io.SeekStart); err != nil {
		return err
	}
	return t.Transport.Write(ctx, p, r, mode)
}

// A soma de Sent é o tamanho do plano, também com reenvio e com falha.
func TestSentAddsUpToPlannedBytes(t *testing.T) {
	src, local := fixture(t, map[string]string{"boa.txt": "0123456789", "ruim.txt": "abcdef", "z.txt": "zzzz"})
	tr := retry{local_()}
	p := plan.Build(plan.Input{Local: local, Caps: tr.Caps()})
	var bytes int64
	back, done := false, 0
	res, _ := Run(context.Background(), Params{T: tr, Root: root(t), Src: src, Plan: p, Local: local, Concurrency: 3,
		Sent: func(n int64, d bool) {
			bytes += n
			back = back || n < 0
			if d {
				done++
			}
		}})
	if len(res.Failed) != 1 || bytes != 20 || done != 3 || !back {
		t.Errorf("falhas %v, bytes %d, prontos %d, voltou %v", res.Failed, bytes, done, back)
	}
}
