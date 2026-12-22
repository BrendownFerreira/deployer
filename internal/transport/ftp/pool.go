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
	dead   error // o servidor não respondeu a uma conexão nova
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
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			<-p.sem
			return nil, errClosed
		}
		var c *conn
		if n := len(p.idle); n > 0 {
			c, p.idle = p.idle[n-1], p.idle[:n-1]
		}
		p.mu.Unlock()
		if c == nil {
			break
		}
		if time.Since(c.last) < idleCheck || c.NoOp() == nil {
			return c, nil
		}
		c.Quit()
	}
	p.mu.Lock()
	err := p.dead
	p.mu.Unlock()
	var sc *ftp.ServerConn
	if err == nil {
		sc, err = p.dial(ctx)
	}
	if err != nil {
		var ne net.Error
		if ctx.Err() == nil && errors.As(err, &ne) && ne.Timeout() { // senão cada arquivo restante esperaria o prazo de novo
			p.mu.Lock()
			p.dead = err
			p.mu.Unlock()
		}
		<-p.sem
		return nil, err
	}
	return &conn{ServerConn: sc, last: time.Now()}, nil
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
	c.Quit()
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
