package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
)

// Sink é o destino de um Fetch, zerado a cada tentativa. *os.File serve.
type Sink interface {
	io.Writer
	io.Seeker
	Truncate(size int64) error
}

var (
	// ErrLost: a rede caiu e as tentativas acabaram. Nada mais neste destino vai funcionar agora.
	ErrLost = errors.New("conexão perdida")
	// ErrSink: o Sink recusou a gravação (disco daqui). Nunca é queda de rede.
	ErrSink = errors.New("não consegui gravar nesta máquina")
	// ErrShort: vieram menos bytes que o listado e o arquivo segue igual no servidor. Não embrulha
	// io.EOF nem io.ErrUnexpectedEOF, que o SFTP lê como queda da conexão de todos.
	ErrShort = errors.New("a cópia foi interrompida antes do fim")
	// ErrSize: o servidor listou um tamanho negativo, ou acima de MaxInt64, que vira negativo em Info.Size.
	ErrSize = errors.New("tamanho inválido informado pelo servidor")

	errFull = errors.New("limite da cópia")
)

// lost marca err como ErrLost sem mudar a mensagem.
type lost struct{ error }

func (l lost) Unwrap() error      { return l.error }
func (lost) Is(target error) bool { return target == ErrLost }

func Lost(err error) error { return lost{err} }

// Capped grava em Sink até o tamanho listado, conta o que passou e para no cancelamento. O limite fica
// no escritor: um io.LimitReader em volta do leitor SFTP derruba a cópia para um bloco por ida e volta.
type Capped struct {
	ctx  context.Context
	dst  Sink
	left int64
	N    int64 // bytes gravados
	More bool  // veio ao menos um byte além do limite: o arquivo cresceu
}

// NewCapped zera dst. Um size negativo é recusado antes disso: Write entraria em pânico ao cortar por ele.
func NewCapped(ctx context.Context, dst Sink, size int64) (*Capped, error) {
	if size < 0 {
		return nil, ErrSize
	}
	err := dst.Truncate(0)
	if err == nil {
		_, err = dst.Seek(0, io.SeekStart)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSink, err)
	}
	return &Capped{ctx: ctx, dst: dst, left: size}, nil
}

func (c *Capped) Write(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	keep := b[:min(int64(len(b)), c.left)]
	n, err := c.dst.Write(keep)
	c.N, c.left = c.N+int64(n), c.left-int64(n)
	if err != nil {
		return n, fmt.Errorf("%w: %w", ErrSink, err)
	}
	if len(keep) < len(b) {
		c.More = true
		return n, errFull
	}
	return n, nil
}

// Settle julga uma cópia terminada (docs/design/pull.md §9). copyErr é o erro da cópia; stat consulta o arquivo no
// servidor e só é chamada quando precisa: sem data na listagem, só quando vieram menos bytes.
func (c *Capped) Settle(want Info, copyErr error, stat func() (Info, error)) (grew bool, err error) {
	if copyErr != nil && !errors.Is(copyErr, errFull) {
		return false, copyErr
	}
	if c.More {
		return true, nil
	}
	if c.N == want.Size && !want.HasMTime {
		return false, nil
	}
	now, err := stat()
	switch {
	case err != nil:
		return false, err
	case now.Size == want.Size && (!want.HasMTime || now.MTime.Equal(want.MTime)):
		if c.N < want.Size {
			return false, ErrShort
		}
		return false, nil
	case c.N == want.Size && now.Size > want.Size:
		return true, nil
	}
	return false, fmt.Errorf("%w no servidor durante a cópia", ErrChanged)
}
