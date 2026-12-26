package ftp

import (
	"context"
	"errors"
	"net"
	"net/textproto"
	"sync"
	"time"

	"github.com/jlaffaye/ftp"
)

// idleCheck: conexão parada por mais tempo que isso é testada com NOOP antes de voltar a uso,
// porque servidores FTP derrubam sessões ociosas sem avisar.
const idleCheck = 10 * time.Second

// dialPause: quanto esperar para tentar outra conexão depois de uma que ficou sem resposta.
const dialPause = 30 * time.Second

var errClosed = errors.New("ftp: transporte fechado")

type conn struct {
	*ftp.ServerConn
	last time.Time
}

// pool mantém até max conexões, criadas sob demanda. Cada conexão é usada por uma goroutine
// por vez: get entrega com exclusividade e put devolve.
type pool struct {
	dial func(context.Context) (*ftp.ServerConn, error)
	sem  chan struct{} // uma ficha por conexão em uso ou criação

	mu     sync.Mutex
	idle   []*conn
	closed bool
	live   int       // conexões abertas, em uso ou ociosas
	noDial time.Time // o servidor não respondeu a uma conexão nova: até aqui não tenta outra
	mute   error     // o erro dessa vez
}

func newPool(max int, dial func(context.Context) (*ftp.ServerConn, error)) *pool {
	return &pool{dial: dial, sem: make(chan struct{}, max)}
}

func (p *pool) get(ctx context.Context) (*conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case p.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	fail := func(err error) (*conn, error) { <-p.sem; return nil, err }
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return fail(errClosed)
		}
		var c *conn
		if n := len(p.idle); n > 0 {
			c, p.idle = p.idle[n-1], p.idle[:n-1]
		}
		live, waiting, mute := p.live, time.Now().Before(p.noDial), p.mute
		p.mu.Unlock()
		switch {
		case c != nil:
			if time.Since(c.last) < idleCheck {
				return c, nil
			}
			free := context.AfterFunc(ctx, func() { c.Quit() }) // só fechar o controle solta a espera pela resposta
			if err := c.NoOp(); free() && err == nil {
				return c, nil
			}
			p.discard(c)
			if ctx.Err() != nil {
				return fail(ctx.Err())
			}
			continue
		case waiting && live == 0: // senão cada arquivo restante esperaria o prazo de novo
			return fail(mute)
		case waiting: // há conexão boa em uso: espera por ela
			select {
			case <-time.After(100 * time.Millisecond):
				continue
			case <-ctx.Done():
				return fail(ctx.Err())
			}
		}
		sc, err := p.dial(ctx)
		var ne net.Error
		p.mu.Lock()
		if err == nil {
			p.live++
			p.mu.Unlock()
			return &conn{ServerConn: sc, last: time.Now()}, nil
		}
		dl, has := ctx.Deadline()
		own := ctx.Err() != nil || has && !time.Now().Before(dl) // o prazo de quem chamou não diz nada do servidor
		timeout := !own && errors.As(err, &ne) && ne.Timeout()
		if timeout {
			p.noDial, p.mute = time.Now().Add(dialPause), err
		}
		p.mu.Unlock()
		if !timeout {
			return fail(err)
		}
	}
}

func (p *pool) discard(c *conn) {
	p.mu.Lock()
	p.live--
	p.mu.Unlock()
	c.Quit()
}

// put devolve a conexão. Erro que não seja uma resposta do servidor (rede, cancelamento,
// protocolo fora de sincronia) descarta a conexão em vez de reaproveitá-la.
func (p *pool) put(c *conn, err error) {
	defer func() { <-p.sem }()
	p.mu.Lock()
	if !broken(err) && !p.closed {
		c.last = time.Now()
		p.idle = append(p.idle, c)
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	p.discard(c)
}

// drop descarta as conexões ociosas: quando a rede pisca, elas caíram junto com a que falhou.
func (p *pool) drop() {
	p.mu.Lock()
	idle := p.idle
	p.idle = nil
	p.mu.Unlock()
	for _, c := range idle {
		p.discard(c)
	}
}

func (p *pool) close() {
	p.mu.Lock()
	p.closed = true
	idle := p.idle
	p.idle = nil
	p.mu.Unlock()
	for _, c := range idle {
		c.Quit()
	}
}

// broken diz se err deixa a conexão inutilizável. Uma resposta 4xx/5xx do servidor não deixa.
func broken(err error) bool {
	if err == nil {
		return false
	}
	var te *textproto.Error
	return !errors.As(err, &te)
}

// dropped soma a broken o 421, com que o servidor recusa ou encerra a conexão de controle.
func dropped(err error) bool {
	var te *textproto.Error
	return broken(err) || errors.As(err, &te) && te.Code == 421
}
