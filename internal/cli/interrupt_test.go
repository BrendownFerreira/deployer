package cli

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"
)

// Ctrl-C na pergunta: a leitura do teclado não volta sozinha, e a trava ficava no destino.
func TestLineStopsOnCancel(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	a := &app{in: r, out: &bytes.Buffer{}, err: &bytes.Buffer{}}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	done := make(chan string, 1)
	go func() { done <- a.line(ctx) }()
	select {
	case s := <-done:
		if yes(s) {
			t.Fatalf("cancelar virou %q", s)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a pergunta ignorou o cancelamento")
	}
}
