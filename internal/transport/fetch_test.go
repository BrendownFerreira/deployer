package transport

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSettle(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	other := errors.New("outro erro")
	listed := Info{Size: 10, MTime: t0, HasMTime: true}
	for _, c := range []struct {
		name  string
		n     int
		want  Info
		copy  error
		now   *Info // nil: a consulta não pode ser feita
		grew  bool
		err   error
		wrote int64
	}{
		{"inteiro", 10, listed, nil, &listed, false, nil, 10},
		{"cresceu durante a cópia", 12, listed, nil, nil, true, nil, 10},
		{"cresceu depois do último byte", 10, listed, nil, &Info{Size: 12, MTime: t0, HasMTime: true}, true, nil, 10},
		{"interrompida", 7, listed, nil, &listed, false, ErrShort, 7},
		{"veio menos e o servidor cresceu", 7, listed, nil, &Info{Size: 12, MTime: t0, HasMTime: true}, false, ErrChanged, 7},
		{"encolheu", 7, listed, nil, &Info{Size: 7, MTime: t0, HasMTime: true}, false, ErrChanged, 7},
		{"trocado com o mesmo tamanho", 10, listed, nil, &Info{Size: 10, MTime: t0.Add(time.Second), HasMTime: true}, false, ErrChanged, 10},
		{"sem data, inteiro", 10, Info{Size: 10}, nil, nil, false, nil, 10},
		{"sem data, interrompida", 7, Info{Size: 10}, nil, &Info{Size: 10}, false, ErrShort, 7},
		{"erro da cópia", 7, listed, other, nil, false, other, 7},
	} {
		f, err := os.Create(filepath.Join(t.TempDir(), "d"))
		if err != nil {
			t.Fatal(err)
		}
		w, err := NewCapped(context.Background(), f, c.want.Size)
		if err != nil {
			t.Fatal(err)
		}
		_, werr := w.Write(make([]byte, c.n))
		if c.copy == nil {
			c.copy = werr
		}
		grew, err := w.Settle(c.want, c.copy, func() (Info, error) {
			if c.now == nil {
				t.Errorf("%s: consultou o servidor sem precisar", c.name)
				return Info{}, nil
			}
			return *c.now, nil
		})
		if grew != c.grew || !errors.Is(err, c.err) || (err == nil) != (c.err == nil) {
			t.Errorf("%s: %v, %v", c.name, grew, err)
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%s: %v seria lido como queda da conexão", c.name, err)
		}
		if fi, _ := f.Stat(); fi.Size() != c.wrote {
			t.Errorf("%s: gravou %d bytes", c.name, fi.Size())
		}
		f.Close()
	}
}

func TestSettleStatError(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "d"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w, _ := NewCapped(context.Background(), f, 10)
	fail := errors.New("a consulta falhou")
	if grew, err := w.Settle(Info{Size: 10}, nil, func() (Info, error) { return Info{}, fail }); grew || err != fail {
		t.Fatalf("%v, %v", grew, err)
	}
}

// Um servidor FTP pode listar um tamanho acima de MaxInt64, que chega aqui negativo.
func TestCappedRefusesNegativeSize(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "d"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString("abc")
	_, err = NewCapped(context.Background(), f, -1)
	if !errors.Is(err, ErrSize) || errors.Is(err, ErrSink) || errors.Is(err, ErrLost) || errors.Is(err, ErrShort) {
		t.Fatalf("err = %v", err)
	}
	if fi, _ := f.Stat(); fi.Size() != 3 {
		t.Fatalf("zerou o destino antes de recusar: %d bytes", fi.Size())
	}
}

type badSink struct{ *os.File }

func (badSink) Write([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestCappedStops(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "d"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ctx, cancel := context.WithCancel(context.Background())
	w, _ := NewCapped(ctx, f, 10)
	cancel()
	if _, err := w.Write([]byte("x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelado: %v", err)
	}
	w, _ = NewCapped(context.Background(), badSink{f}, 10)
	if _, err := w.Write([]byte("x")); !errors.Is(err, ErrSink) {
		t.Fatalf("disco: %v", err)
	}
}
