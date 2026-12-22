package ftp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"strings"
	"sync"
	"time"
)

// siteSession é uma conexão de controle própria só para SITE CHMOD: a biblioteca jlaffaye/ftp
// não expõe comandos arbitrários. Uma sessão, usada em série e aberta só quando há o que
// aplicar; comandos de controle são curtos, então a fila não pesa perto das transferências.
type siteSession struct {
	dial func(ctx context.Context) (*textproto.Conn, error)
	mu   sync.Mutex
	tp   *textproto.Conn
}

// newSiteDial devolve a função que abre e autentica uma sessão de controle (TLS como o Dial).
func newSiteDial(addr, mode, user, pass string, tlsCfg *tls.Config, stall time.Duration) func(context.Context) (*textproto.Conn, error) {
	return func(ctx context.Context) (*textproto.Conn, error) {
		nc, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, err
		}
		fail := func(err error) (*textproto.Conn, error) { nc.Close(); return nil, err }
		ic := &idleConn{Conn: nc}
		var c net.Conn = ic
		if dl, ok := ctx.Deadline(); ok {
			nc.SetDeadline(dl)
		} else {
			nc.SetDeadline(time.Now().Add(min(2*dialTimeout, stall)))
		}
		if mode == "implicit" {
			c = tls.Client(ic, tlsCfg)
		}
		tp := textproto.NewConn(c)
		if _, _, err := tp.ReadResponse(2); err != nil {
			return fail(err)
		}
		if mode == "explicit" {
			if _, _, err := cmd(tp, 2, "AUTH TLS"); err != nil {
				return fail(err)
			}
			c = tls.Client(ic, tlsCfg)
			tp = textproto.NewConn(c)
		}
		code, _, err := cmd(tp, 0, "USER %s", user)
		if err != nil {
			return fail(err)
		}
		if code != 230 && code != 331 { // o código segue junto: 4xx é limite temporário, 5xx recusa
			return fail(&textproto.Error{Code: code, Msg: "usuário recusado"})
		}
		if code == 331 {
			if _, _, err := cmd(tp, 2, "PASS %s", pass); err != nil {
				var te *textproto.Error
				if errors.As(err, &te) {
					err = &textproto.Error{Code: te.Code, Msg: "senha recusada"}
				}
				return fail(err)
			}
		}
		nc.SetDeadline(time.Time{})
		ic.limit = stall // até aqui valia o prazo do login
		return tp, nil
	}
}

// cmd envia um comando e lê a resposta; expect 0 aceita qualquer código.
func cmd(tp *textproto.Conn, expect int, format string, args ...any) (int, string, error) {
	line := fmt.Sprintf(format, args...)
	if strings.ContainsAny(line, "\r\n") { // evita injeção de um segundo comando
		return 0, "", errCtrlChar
	}
	if _, err := tp.Cmd("%s", line); err != nil {
		return 0, "", err
	}
	return tp.ReadResponse(expect)
}

// chmod aplica SITE CHMOD. Erro de rede reabre a sessão uma vez (sessão ociosa derrubada).
func (s *siteSession) chmod(ctx context.Context, p string, mode uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for try := 0; ; try++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.tp == nil {
			tp, err := s.dial(ctx)
			if err != nil {
				return &siteDialError{err}
			}
			s.tp = tp
		}
		_, _, err := cmd(s.tp, 2, "SITE CHMOD %o %s", mode&0o7777, p)
		if err == nil || !broken(err) || errors.Is(err, errCtrlChar) {
			return err
		}
		s.tp.Close()
		s.tp = nil
		if try == 1 {
			return err
		}
	}
}

func (s *siteSession) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tp != nil {
		cmd(s.tp, 0, "QUIT")
		s.tp.Close()
		s.tp = nil
	}
}

// siteDialError: a sessão de controle do SITE não abriu ou não autenticou.
type siteDialError struct{ err error }

func (e *siteDialError) Error() string {
	return "ftp: sessão de controle para SITE CHMOD: " + e.err.Error()
}
func (e *siteDialError) Unwrap() error { return e.err }
