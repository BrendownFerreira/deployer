// Package sftp é o transporte SFTP: cadeia de autenticação do design §5.3 e known_hosts obrigatório.
package sftp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// Options ajusta o Dial. Os zeros são os padrões de produção; os campos existem para teste e para flags.
type Options struct {
	AcceptNewHost  bool                // grava hosts desconhecidos no known_hosts (nunca ignora a verificação)
	KnownHostsPath string              // padrão <HomeDir>/.ssh/known_hosts
	Getenv         func(string) string // padrão os.Getenv
	HomeDir        string              // padrão os.UserHomeDir(); de onde vêm as chaves padrão
	NoAgent        bool                // não consulta o agente SSH
	Warn           func(string)        // avisos sem segredo; padrão: Warnings() do transporte
}

const (
	dialTimeout  = 15 * time.Second
	posixRenameX = "posix-rename@openssh.com"
)

// Dial conecta, verifica a chave do host, autentica e abre o subsistema sftp.
func Dial(ctx context.Context, tg *config.Target, o Options) (_ transport.Transport, err error) {
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	var warns []string // sem o.Warn, os avisos saem em Warnings() ou, se o Dial falhar, no erro
	if o.Warn == nil {
		o.Warn = func(m string) { warns = append(warns, m) }
		defer func() {
			if err != nil && len(warns) > 0 {
				err = fmt.Errorf("%w (%s)", err, strings.Join(warns, "; "))
			}
		}()
	}
	if o.HomeDir == "" {
		o.HomeDir, _ = os.UserHomeDir()
	}
	if o.KnownHostsPath == "" {
		if o.HomeDir == "" {
			return nil, errors.New("sftp: sem pasta de usuário para localizar o known_hosts")
		}
		o.KnownHostsPath = filepath.Join(o.HomeDir, ".ssh", "known_hosts")
	}
	if tg.Host == "" || tg.User == "" {
		return nil, errors.New("sftp: host e user são obrigatórios")
	}
	methods, closers, err := buildAuth(tg, o)
	if err != nil {
		return nil, err
	}
	closeAll := func() {
		for _, c := range closers {
			c.Close()
		}
	}
	hk, err := newHostKeyChecker(o.KnownHostsPath, o.AcceptNewHost)
	if err != nil {
		closeAll()
		return nil, err
	}
	port := tg.Port
	if port == 0 {
		port = 22
	}
	addr := net.JoinHostPort(tg.Host, strconv.Itoa(port))
	cfg := &ssh.ClientConfig{User: tg.User, Auth: methods, HostKeyCallback: hk.callback}

	cl, err := connect(ctx, addr, cfg)
	if algos := hk.retryAlgos(); err != nil && algos != nil {
		// known_hosts tem outro tipo de chave para este host: pede esse tipo e verifica de novo.
		cfg.HostKeyAlgorithms = algos
		first := err
		if cl, err = connect(ctx, addr, cfg); err != nil && !hk.isVerified() {
			// a chave nem chegou a ser aceita: não perde o "chave não confere" original.
			// Se foi aceita, a falha é outra (senha, rede, ctx) e vale sozinha.
			err = fmt.Errorf("%w (nova tentativa com a chave conhecida: %w)", first, err)
		}
	}
	if err != nil {
		closeAll()
		return nil, err
	}
	sc, err := sftp.NewClient(cl)
	if err != nil {
		cl.Close()
		closeAll()
		return nil, fmt.Errorf("sftp: abrindo subsistema: %w", err)
	}
	_, posix := sc.HasExtension(posixRenameX)
	return &client{
		c: sc, ssh: cl, closers: closers, posixRename: posix, warns: warns,
		caps: transport.Caps{MTime: true, Chmod: true, Parallel: max(tg.Concurrency, 1)},
	}, nil
}

// connect faz TCP + handshake respeitando ctx e um prazo; o prazo sai depois do handshake.
func connect(ctx context.Context, addr string, cfg *ssh.ClientConfig) (*ssh.Client, error) {
	conn, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	dl := time.Now().Add(2 * dialTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(dl) {
		dl = d
	}
	conn.SetDeadline(dl)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	sc, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if !stop() { // ctx cancelado no meio: devolve o motivo, não "use of closed network connection"
		err = ctx.Err()
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	return ssh.NewClient(sc, chans, reqs), nil
}

type client struct {
	c           *sftp.Client
	ssh         *ssh.Client
	closers     []io.Closer
	posixRename bool
	caps        transport.Caps
	warns       []string // só escritos no Dial
}

func (s *client) Caps() transport.Caps { return s.caps }

// Warnings devolve os avisos do Dial (sem segredos).
func (s *client) Warnings() []string { return s.warns }

func (s *client) Home(context.Context) (string, error) { return s.c.RealPath(".") }

func (s *client) Close() error {
	err := s.c.Close()
	s.ssh.Close()
	for _, c := range s.closers {
		c.Close()
	}
	return err
}

// mapErr troca "no such file" do protocolo por fs.ErrNotExist.
func mapErr(err error) error {
	var se *sftp.StatusError
	if errors.As(err, &se) && se.FxCode() == sftp.ErrSSHFxNoSuchFile && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %w", fs.ErrNotExist, err)
	}
	return err
}

func info(rel string, fi fs.FileInfo) transport.Info {
	return transport.Info{
		Path: rel, Dir: fi.IsDir(), Symlink: fi.Mode()&fs.ModeSymlink != 0,
		Size: fi.Size(), MTime: fi.ModTime(), HasMTime: true,
		Mode: transport.UnixMode(fi.Mode()), HasMode: true,
	}
}

func (s *client) List(ctx context.Context, root string, prune func(string, bool) bool) ([]transport.Info, error) {
	var out []transport.Info
	var walk func(dir, rel string) error
	walk = func(dir, rel string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := s.c.ReadDir(dir)
		if err != nil {
			if rel == "" && errors.Is(mapErr(err), fs.ErrNotExist) {
				return nil // raiz ausente: vazio
			}
			return mapErr(err)
		}
		for _, fi := range entries {
			r := path.Join(rel, fi.Name())
			if prune != nil && prune(r, fi.IsDir()) {
				continue
			}
			out = append(out, info(r, fi))
			if fi.IsDir() {
				if err := walk(path.Join(dir, fi.Name()), r); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return out, walk(root, "")
}

func (s *client) Stat(_ context.Context, p string) (transport.Info, error) {
	fi, err := s.c.Lstat(p)
	if err != nil {
		return transport.Info{}, mapErr(err)
	}
	return info(p, fi), nil
}

func (s *client) Read(ctx context.Context, p string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := s.c.Open(p)
	if err != nil {
		return nil, mapErr(err)
	}
	return f, nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}

func (s *client) Write(ctx context.Context, p string, r io.Reader, mode uint32) (err error) {
	var rnd [8]byte
	if _, err = rand.Read(rnd[:]); err != nil {
		return err
	}
	tmp := p + "." + hex.EncodeToString(rnd[:]) + ".deployer-tmp"
	// O_EXCL: um symlink plantado no nome do temporário não redireciona a escrita.
	f, err := s.c.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return mapErr(err)
	}
	closed := false
	defer func() {
		if err != nil {
			if !closed {
				f.Close()
			}
			s.c.Remove(tmp)
		}
	}()
	// Durante o envio o temporário fica 0600; o modo final só entra depois do conteúdo.
	// Mode 0 = padrão do servidor: lê o modo que ele deu e o restaura no fim.
	// Restringir é o melhor esforço: se o servidor recusar, só mode != 0 vira erro; com mode 0
	// o servidor segue com o padrão dele (sem restringir não há o que restaurar).
	final, canRestrict := transport.FileMode(mode), true
	if mode == 0 {
		fi, serr := f.Stat()
		if canRestrict = serr == nil; canRestrict {
			final = fi.Mode()
		}
	}
	restricted := false
	if canRestrict {
		cerr := f.Chmod(0o600)
		if cerr != nil {
			cerr = s.c.Chmod(tmp, 0o600)
		}
		if cerr != nil && mode != 0 {
			return cerr
		}
		restricted = cerr == nil
	}
	if _, err = io.Copy(f, ctxReader{ctx, r}); err != nil {
		return err
	}
	if restricted || mode != 0 {
		// alguns servidores recusam FSETSTAT (pelo handle) e aceitam SETSTAT (pelo caminho)
		if err = f.Chmod(final); err != nil {
			if err = s.c.Chmod(tmp, final); err != nil {
				return err
			}
		}
	}
	closed = true
	if err = f.Close(); err != nil {
		return err
	}
	return s.rename(tmp, p)
}

func (s *client) rename(from, to string) error {
	if s.posixRename {
		return s.c.PosixRename(from, to)
	}
	if fi, err := s.c.Lstat(to); err == nil {
		if fi.IsDir() {
			return fmt.Errorf("%s é uma pasta", to)
		}
		if err := s.c.Remove(to); err != nil { // janela não atômica, só sem posix-rename
			return err
		}
	}
	return s.c.Rename(from, to)
}

func (s *client) Chmod(_ context.Context, p string, mode uint32) error {
	return mapErr(s.c.Chmod(p, transport.FileMode(mode)))
}

func (s *client) Mkdir(_ context.Context, p string) error { return s.c.MkdirAll(p) }

func (s *client) Remove(_ context.Context, p string) error { return mapErr(s.c.Remove(p)) }

// Run executa cmd numa nova sessão SSH da mesma conexão, sem pseudo-terminal.
// Cancelar o contexto fecha a sessão. Exit != 0 volta em exit, com err nil.
func (s *client) Run(ctx context.Context, cmd string, stdout, stderr io.Writer) (int, error) {
	if err := ctx.Err(); err != nil { // cancelado: o comando não pode chegar ao servidor
		return -1, err
	}
	sess, err := s.ssh.NewSession()
	if err != nil {
		return -1, err
	}
	defer sess.Close()
	sess.Stdout, sess.Stderr = stdout, stderr
	if err := sess.Start(cmd); err != nil {
		return -1, err
	}
	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()
	select {
	case <-ctx.Done():
		sess.Close()
		<-done // as cópias de saída terminam antes de devolver
		return -1, ctx.Err()
	case err := <-done:
		var ee *ssh.ExitError
		if err == nil {
			return 0, nil
		}
		if errors.As(err, &ee) {
			return ee.ExitStatus(), nil
		}
		return -1, err
	}
}
