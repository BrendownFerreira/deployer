package pull

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

// Outcome é o que aconteceu com um arquivo que Transfer tentou baixar.
type Outcome struct {
	Item Item
	Got  Got
	Err  error
}

// fatal: depois destes nada mais funciona, nem no servidor nem nesta máquina.
func fatal(err error) bool {
	return errors.Is(err, transport.ErrLost) || errors.Is(err, transport.ErrSink)
}

// Transfer baixa os Download e Verify de s e anota em reg os que chegaram; o Save é de quem chama,
// também depois de erro. root é o path do alvo. done é chamado em série.
// O erro é só o que para tudo: ErrLost, ErrSink ou cancelamento; o de um arquivo vai no Outcome.
func Transfer(ctx context.Context, t transport.Transport, root string, s *Source, d *Dest, reg *Registry,
	concurrency int, done func(Outcome)) ([]Outcome, error) {
	var todo []Item
	for _, it := range s.Items {
		if it.Action == Download || it.Action == Verify {
			todo = append(todo, it)
		}
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	jobs, results := make(chan Item), make(chan Outcome)
	var wg sync.WaitGroup
	for range min(max(concurrency, 1), len(todo)) {
		wg.Go(func() {
			for it := range jobs {
				if ctx.Err() != nil {
					continue
				}
				rel := it.Remote.Path
				got, err := d.Get(ctx, t, s.From(root, rel), s.Name(rel), it)
				// Interrompido pela parada: o erro dele não é uma falha do arquivo.
				if err != nil && ctx.Err() != nil {
					continue
				}
				if fatal(err) {
					cause := fmt.Errorf("%w", err) // um valor só deste worker: a mesma sentinela pode vir de vários
					stop(cause)                    // aqui, e não em quem recebe: este worker não pode pegar o próximo
					if context.Cause(ctx) != cause {
						continue // outro parou antes: é a mesma queda, e não outra falha
					}
				}
				results <- Outcome{it, got, err}
			}
		})
	}
	go func() {
		for _, it := range todo {
			jobs <- it
		}
		close(jobs)
		wg.Wait()
		close(results)
	}()
	var out []Outcome
	for o := range results {
		if o.Err == nil {
			r := o.Item.Remote
			reg.Set(r.Path, Rec{Size: r.Size, MTime: r.MTime, LocalSize: o.Got.Local.Size(), LocalMTime: o.Got.Local.ModTime()})
		}
		if done != nil {
			done(o)
		}
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b Outcome) int { return strings.Compare(a.Item.Remote.Path, b.Item.Remote.Path) })
	if err := context.Cause(ctx); fatal(err) {
		return out, err
	}
	return out, ctx.Err()
}
