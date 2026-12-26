package sftp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

const (
	defaultStall     = time.Minute
	defaultReconnect = time.Minute
	maxTries         = 3 // vezes que uma mesma operação pode perder a conexão
)

var errClosed = errors.New("sftp: transporte fechado")

// link é uma conexão viva: SSH e subsistema sftp.
type link struct {
	c           *sftp.Client
	ssh         *ssh.Client
	posixRename bool
	gone        chan struct{} // fechado quando a conexão SSH termina
}

func (l *link) isGone() bool {
	select {
	case <-l.gone:
		return true
	default:
		return false
	}
}

func (l *link) close() error {
	err := l.c.Close()
	l.ssh.Close()
	return err
}

// netErr diz se err é queda ou falta de rede, e não uma resposta do servidor (ou erro de um arquivo local).
func netErr(err error) bool {
	var op *net.OpError
	return errors.Is(err, sftp.ErrSSHFxConnectionLost) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) || errors.As(err, &op)
}

// watched anota o último tráfego da conexão.
type watched struct {
	net.Conn
	last atomic.Pointer[time.Time]
}

func (w *watched) touch() { t := time.Now(); w.last.Store(&t) }

func (w *watched) Read(b []byte) (int, error) {
	n, err := w.Conn.Read(b)
	if n > 0 {
		w.touch()
	}
	return n, err
}

func (w *watched) Write(b []byte) (int, error) {
	n, err := w.Conn.Write(b)
	if n > 0 {
		w.touch()
	}
	return n, err
}

// watch provoca tráfego quando a conexão está quieta e a fecha após stall sem nenhum byte:
// num servidor congelado nada volta, e sem isto toda operação esperaria para sempre.
func (w *watched) watch(cl *ssh.Client, stall time.Duration, gone <-chan struct{}) {
	tick := time.NewTicker(stall / 4)
	defer tick.Stop()
	var asking atomic.Bool
	for {
		select {
		case <-gone:
			return
		case <-tick.C:
		}
		idle := time.Since(*w.last.Load())
		if idle >= stall {
			w.Close()
			return
		}
		if idle >= stall/4 && asking.CompareAndSwap(false, true) { // uma por vez: as sem resposta não contam como tráfego
			go func() {
				defer asking.Store(false)
				cl.SendRequest("keepalive@openssh.com", true, nil)
			}()
		}
	}
}

// open conecta, verifica a chave do host, autentica e abre o subsistema sftp.
func (s *client) open(ctx context.Context) (*link, error) {
	hk, err := newHostKeyChecker(s.o.KnownHostsPath, s.o.AcceptNewHost)
	if err != nil {
		return nil, err
	}
	cfg := *s.cfg
	cfg.HostKeyCallback = hk.callback
	cl, conn, err := connect(ctx, s.addr, &cfg)
	if algos := hk.retryAlgos(); err != nil && algos != nil {
		// known_hosts tem outro tipo de chave para este host: pede esse tipo e verifica de novo.
		cfg.HostKeyAlgorithms = algos
		first := err
		if cl, conn, err = connect(ctx, s.addr, &cfg); err != nil && !hk.isVerified() {
			// a chave nem chegou a ser aceita: não perde o "chave não confere" original.
			// Se foi aceita, a falha é outra (senha, rede, ctx) e vale sozinha.
			err = fmt.Errorf("%w (nova tentativa com a chave conhecida: %w)", first, err)
		}
	}
	if err != nil {
		return nil, err
	}
	gone := make(chan struct{})
	go func() { cl.Wait(); close(gone) }()
	go conn.watch(cl, s.o.Stall, gone)
	sc, err := sftp.NewClient(cl)
	if err != nil {
		cl.Close()
		return nil, fmt.Errorf("sftp: abrindo subsistema: %w", err)
	}
	_, posix := sc.HasExtension(posixRenameX)
	return &link{c: sc, ssh: cl, posixRename: posix, gone: gone}, nil
}

// get devolve a conexão atual ou refaz a que caiu. Depois de desistir, falha na hora:
// senão cada arquivo restante esperaria o prazo inteiro de novo.
func (s *client) get(ctx context.Context) (*link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch {
	case s.closed:
		return nil, errClosed
	case s.dead != nil:
		return nil, s.dead
	case !s.cur.isGone():
		return s.cur, nil
	}
	s.cur.close()
	wctx, cancel := context.WithTimeout(ctx, s.o.Reconnect)
	defer cancel()
	var last error
	for wait := 500 * time.Millisecond; ; wait = min(2*wait, 10*time.Second) {
		l, err := s.open(wctx)
		if err == nil {
			s.cur = l
			if !s.redone {
				s.redone = true
				s.warns = append(s.warns, "a conexão com o servidor caiu e foi refeita")
			}
			return l, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if last == nil || wctx.Err() == nil { // o "prazo esgotado" do fim não esconde a causa
			last = err
		}
		if netErr(err) {
			select {
			case <-time.After(wait):
			case <-wctx.Done():
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !netErr(err) || wctx.Err() != nil { // recusa do servidor não melhora insistindo
			s.dead = fmt.Errorf("a conexão caiu e não deu para refazer: %w", last)
			return nil, s.dead
		}
	}
}

// do roda f e a repete numa conexão nova quando a atual cai no meio.
// f pode ter sido aplicada no servidor sem a resposta chegar: precisa tolerar a repetição.
func (s *client) do(ctx context.Context, f func(l *link) error) error {
	for try := 1; ; try++ {
		l, err := s.get(ctx)
		if err != nil {
			if ctx.Err() == nil {
				err = transport.Lost(err)
			}
			return err
		}
		if err = f(l); err == nil || ctx.Err() != nil || errors.Is(err, transport.ErrSink) {
			return err
		}
		down := l.isGone() || netErr(err)
		switch {
		case try == maxTries && down:
			return transport.Lost(err)
		case try < maxTries && errors.Is(err, transport.ErrShort) && !down: // só este arquivo: a conexão fica
			continue
		case try == maxTries || !down:
			return err
		}
		l.ssh.Close()
		<-l.gone
	}
}

// Create usa O_EXCL. Se a conexão cair depois de criar, a repetição devolve fs.ErrExist.
func (s *client) Create(ctx context.Context, p string, data []byte) error {
	return s.do(ctx, func(l *link) error {
		f, err := l.c.OpenFile(p, createExcl)
		if err != nil {
			if _, serr := l.c.Lstat(p); serr == nil { // o OpenSSH responde só "failure" quando o arquivo existe
				return fmt.Errorf("%w: %s", fs.ErrExist, p)
			}
			return mapErr(err)
		}
		_, err = f.Write(data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			l.c.Remove(p)
		}
		return err
	})
}

func (s *client) Rewrite(ctx context.Context, p string, data []byte, check func([]byte) bool) error {
	return s.do(ctx, func(l *link) error {
		f, err := l.c.OpenFile(p, os.O_RDWR)
		if err != nil {
			if err = mapErr(err); !netErr(err) && !errors.Is(err, fs.ErrNotExist) { // há servidor que não abre para ler e gravar
				err = fmt.Errorf("%w: %w", transport.ErrUnsupported, err)
			}
			return err
		}
		cur, err := io.ReadAll(io.LimitReader(f, 64<<10)) // só a trava passa por aqui; cortada, check a recusa
		if err == nil && !check(cur) {
			err = transport.ErrChanged
		}
		if err == nil {
			_, err = f.WriteAt(data, 0)
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return err
	})
}

// alive lê a resposta de uma consulta feita só para provar que a conexão vive: qualquer uma do servidor serve, até recusa.
func alive(err error) error {
	if netErr(err) {
		return err
	}
	return nil
}
