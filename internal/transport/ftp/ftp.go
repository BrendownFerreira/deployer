// Package ftp é o transporte FTP/FTPS (explícito, implícito ou texto puro com aviso).
// O estado do deployer nunca fica no servidor FTP por padrão (design §6.1).
package ftp

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/textproto"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jlaffaye/ftp"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// Options ajusta o Dial. Os zeros são os padrões de produção. Não existe opção para
// ignorar a verificação do certificado.
type Options struct {
	Getenv  func(string) string // padrão os.Getenv
	RootCAs *x509.CertPool      // padrão: pool do sistema
	Stall   time.Duration       // leitura ou escrita parada por esse tempo falha; padrão 2min
}

const (
	dialTimeout  = 15 * time.Second
	defaultStall = 2 * time.Minute // folga para o servidor que demora a confirmar um arquivo grande
)

var netDial = (&net.Dialer{Timeout: dialTimeout}).DialContext // os testes a trocam

// idleConn falha a leitura ou escrita que ficar parada por limit (0 = sem limite).
type idleConn struct {
	net.Conn
	limit time.Duration
	gone  context.CancelFunc // só no controle: fechá-lo solta também o connect dos dados
}

func (c *idleConn) Close() error {
	if c.gone != nil {
		c.gone()
	}
	return c.Conn.Close()
}

func (c *idleConn) Read(b []byte) (int, error) {
	if c.limit > 0 {
		c.Conn.SetReadDeadline(time.Now().Add(c.limit))
	}
	return c.Conn.Read(b)
}

func (c *idleConn) Write(b []byte) (int, error) {
	if c.limit > 0 {
		c.Conn.SetWriteDeadline(time.Now().Add(c.limit))
	}
	return c.Conn.Write(b)
}

type client struct {
	pool     *pool
	site     *siteSession
	mtime    bool // o servidor anuncia MLST: listagem com data precisa
	conc     int
	chmodOff atomic.Bool

	mu    sync.Mutex
	warns []string
}

// Dial abre a primeira conexão (valida host, TLS e login) e devolve o transporte.
// A senha vem de tg.LoginPassword e nunca aparece em erro ou aviso.
func Dial(ctx context.Context, tg *config.Target, o Options) (transport.Transport, error) {
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if tg.Host == "" || tg.User == "" {
		return nil, errors.New("ftp: host e user são obrigatórios")
	}
	mode := tg.TLS
	if mode == "" {
		mode = "explicit"
	}
	if mode != "explicit" && mode != "implicit" && mode != "none" {
		return nil, fmt.Errorf("ftp: tls %q inválido (use explicit, implicit ou none)", tg.TLS)
	}
	pass, err := tg.LoginPassword(o.Getenv)
	if err != nil {
		return nil, fmt.Errorf("ftp: %w", err)
	}
	if pass == "" && tg.PasswordEnv != "" {
		return nil, fmt.Errorf("ftp: variável de ambiente %s (password_env) vazia ou ausente", tg.PasswordEnv)
	}
	if tg.Port == 0 {
		return nil, errors.New("ftp: porta não definida")
	}
	addr := net.JoinHostPort(tg.Host, strconv.Itoa(tg.Port))
	var tlsCfg *tls.Config
	if mode != "none" {
		tlsCfg = &tls.Config{
			ServerName: tg.Host, RootCAs: o.RootCAs, MinVersion: tls.VersionTLS12,
			// servidores que exigem reuso de sessão na conexão de dados
			ClientSessionCache: tls.NewLRUClientSessionCache(8),
		}
	}
	if o.Stall == 0 {
		o.Stall = defaultStall
	}
	dialOne := func(ctx context.Context) (*ftp.ServerConn, error) {
		open, gone := context.WithCancel(context.Background())
		free := func() bool { return true }
		var ctl *idleConn // a 1ª conexão é a de controle; as outras são de dados
		dial := func(network, address string) (net.Conn, error) {
			dctx := open // não o ctx de quem conectou: a conexão vive além dele
			if ctl == nil {
				dctx = ctx
			}
			nc, err := netDial(dctx, network, address)
			if err != nil {
				return nil, err
			}
			ic := &idleConn{Conn: nc, limit: o.Stall}
			var c net.Conn = ic
			// no modo explicit a biblioteca cifra o controle depois do AUTH TLS; os dados são por nossa conta
			if mode == "implicit" || mode == "explicit" && ctl != nil {
				c = tls.Client(c, tlsCfg)
			}
			if ctl == nil {
				ic.gone = gone
				free = context.AfterFunc(ctx, func() { ic.Close() }) // solta também a saudação e o login
				ctl, ic.limit = ic, min(o.Stall, 2*dialTimeout)      // conectar e autenticar têm prazo menor
			}
			return c, nil
		}
		opts := []ftp.DialOption{ftp.DialWithDialFunc(dial)}
		switch mode {
		case "explicit":
			opts = append(opts, ftp.DialWithExplicitTLS(tlsCfg))
		case "implicit":
			opts = append(opts, ftp.DialWithTLS(tlsCfg))
		}
		sc, err := ftp.Dial(addr, opts...)
		if err != nil {
			err = fmt.Errorf("ftp: conectando a %s: %w", addr, err)
		} else if err = sc.Login(tg.User, pass); err != nil {
			sc.Quit()
			err = fmt.Errorf("ftp: login em %s: %w", addr, err)
		}
		if !free() { // cancelado no meio: a conexão já foi fechada
			err = ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		ctl.limit = o.Stall
		return sc, nil
	}
	// uma conexão além das dos envios: a trava é renovada mesmo com todos ocupados
	c := &client{
		pool: newPool(max(tg.Concurrency, 1)+1, dialOne),
		site: &siteSession{dial: newSiteDial(addr, mode, tg.User, pass, tlsCfg, o.Stall)},
		conc: max(tg.Concurrency, 1),
	}
	if mode == "none" {
		c.warn("tls none: usuário, senha e arquivos trafegam sem criptografia em " + addr)
	}
	cn, err := c.pool.get(ctx)
	if err != nil {
		return nil, err
	}
	c.mtime = cn.IsTimePreciseInList()
	c.pool.put(cn, nil)
	return c, nil
}

func (c *client) warn(m string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, w := range c.warns {
		if w == m {
			return
		}
	}
	c.warns = append(c.warns, m)
}

// Warnings devolve os avisos acumulados (sem segredos). Seguro para uso concorrente.
func (c *client) Warnings() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.warns...)
}

func (c *client) Caps() transport.Caps {
	return transport.Caps{MTime: c.mtime, Chmod: !c.chmodOff.Load(), Parallel: c.conc}
}

func (c *client) Home(context.Context) (string, error) { return "", transport.ErrUnsupported }

func (c *client) Close() error {
	c.pool.close()
	c.site.close()
	return nil
}

// mapErr troca a resposta 550 (arquivo indisponível) por fs.ErrNotExist.
func mapErr(err error) error {
	var te *textproto.Error
	if errors.As(err, &te) && te.Code == 550 && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %w", fs.ErrNotExist, err)
	}
	return err
}

func (c *client) info(rel string, e *ftp.Entry) transport.Info {
	i := transport.Info{
		Path: rel, Dir: e.Type == ftp.EntryTypeFolder, Symlink: e.Type == ftp.EntryTypeLink,
		Size: int64(e.Size),
	}
	if c.mtime { // sem MLSD a data da listagem tem precisão de minuto: não serve de stat
		i.MTime, i.HasMTime = e.Time, true
	}
	return i
}

func (c *client) List(ctx context.Context, root string, prune func(string, bool) bool) ([]transport.Info, error) {
	if err := checkPath(root); err != nil {
		return nil, err
	}
	cn, err := c.pool.get(ctx)
	if err != nil {
		return nil, err
	}
	var out []transport.Info
	var walk func(dir, rel string) error
	walk = func(dir, rel string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := cn.List(dir)
		if err != nil {
			if rel == "" && errors.Is(mapListErr(err), fs.ErrNotExist) {
				return nil // raiz ausente: vazio
			}
			return mapListErr(err)
		}
		for _, e := range entries {
			if transport.NoEntry(e.Name) {
				continue
			}
			r := path.Join(rel, e.Name)
			dirEntry := e.Type == ftp.EntryTypeFolder
			if prune != nil && prune(r, dirEntry) {
				continue
			}
			if err := transport.TooDeep(r); err != nil {
				return err
			}
			out = append(out, c.info(r, e))
			if dirEntry {
				if err := walk(path.Join(dir, e.Name), r); err != nil {
					return err
				}
			}
		}
		return nil
	}
	err = walk(root, "")
	c.pool.put(cn, err)
	return out, err
}

// statConn consulta uma entrada: MLST quando há; senão, procura o nome na listagem da pasta-mãe.
func (c *client) statConn(cn *conn, p string) (transport.Info, error) {
	clean := path.Clean(p)
	if clean == "/" || clean == "." {
		return transport.Info{Path: p, Dir: true}, nil
	}
	if c.mtime {
		e, err := cn.GetEntry(clean)
		if err != nil {
			return transport.Info{}, mapErr(err)
		}
		return c.info(p, e), nil
	}
	entries, err := cn.List(path.Dir(clean))
	if err != nil {
		return transport.Info{}, mapListErr(err)
	}
	for _, e := range entries {
		if e.Name == path.Base(clean) {
			return c.info(p, e), nil
		}
	}
	return transport.Info{}, fmt.Errorf("%w: %s", fs.ErrNotExist, p)
}

func (c *client) Stat(ctx context.Context, p string) (transport.Info, error) {
	if err := checkPath(p); err != nil {
		return transport.Info{}, err
	}
	cn, err := c.pool.get(ctx)
	if err != nil {
		return transport.Info{}, err
	}
	// só fechar o controle solta a espera por uma resposta que não vem
	free := context.AfterFunc(ctx, func() { cn.Quit() })
	i, err := c.statConn(cn, p)
	if !free() {
		err = ctx.Err() // conexão fechada não volta ao pool
	}
	c.pool.put(cn, err)
	return i, err
}

// reader segura a conexão do pool até o Close.
type reader struct {
	ctx  context.Context
	resp *ftp.Response
	cn   *conn
	pool *pool
	stop func() bool
	eof  bool
	done bool
}

func (r *reader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.resp.Read(b)
	if err == io.EOF {
		r.eof = true
	}
	return n, err
}

func (r *reader) Close() error {
	if r.done {
		return nil
	}
	r.done = true
	if !r.eof { // leitura interrompida: o servidor pode ainda estar enviando, não reaproveita
		// O controle fecha antes dos dados: o Close dos dados espera a resposta final do servidor, que num
		// servidor congelado não vem.
		r.stop()
		r.pool.put(r.cn, errors.New("leitura incompleta"))
		r.resp.Close()
		return nil
	}
	err := r.resp.Close()
	if !r.stop() {
		err = r.ctx.Err()
	}
	r.pool.put(r.cn, err)
	return err
}

func (c *client) Read(ctx context.Context, p string) (io.ReadCloser, error) {
	if err := checkPath(p); err != nil {
		return nil, err
	}
	cn, err := c.pool.get(ctx)
	if err != nil {
		return nil, err
	}
	// o controle fica sob o cancelamento até o Close: EPSV, RETR e o 226 final também travam
	free := context.AfterFunc(ctx, func() { cn.Quit() })
	resp, err := cn.Retr(p)
	if err != nil {
		if !free() {
			err = ctx.Err()
		}
		c.pool.put(cn, err)
		return nil, mapErr(err)
	}
	// cancelamento destrava uma leitura bloqueada na rede
	data := context.AfterFunc(ctx, func() { resp.SetDeadline(time.Now()) })
	stop := func() bool { data(); return free() }
	return &reader{ctx: ctx, resp: resp, cn: cn, pool: c.pool, stop: stop}, nil
}

// Follow consulta p. O FTP não tem uma consulta que siga links: um link só é aceito se listar como pasta.
func (c *client) Follow(ctx context.Context, p string) (transport.Info, error) {
	i, err := c.Stat(ctx, p)
	if err != nil || !i.Symlink {
		return i, err
	}
	var names []string
	if _, err := c.List(ctx, p, func(rel string, dir bool) bool { names = append(names, rel); return dir }); err != nil {
		return transport.Info{}, err
	}
	if len(names) == 0 || len(names) == 1 && names[0] == path.Base(p) { // LIST de um arquivo devolve ele mesmo
		return transport.Info{}, fmt.Errorf("ftp: %s é um link que não dá para seguir; aponte para a pasta ou o arquivo de verdade", p)
	}
	return transport.Info{Path: p, Dir: true}, nil
}

const maxTries = 3

var retryPause = time.Second // cresce a cada tentativa; os testes a encurtam

func (c *client) Fetch(ctx context.Context, p string, want transport.Info, dst transport.Sink) (grew bool, err error) {
	for try := 1; ; try++ {
		var down bool
		grew, down, err = c.fetch(ctx, p, want, dst)
		switch {
		case ctx.Err() != nil:
			return false, ctx.Err()
		case down:
			c.pool.drop()
			if try == maxTries {
				_, serr := c.Stat(ctx, p) // o servidor vivo diz que a queda é só desta cópia
				switch {
				case ctx.Err() != nil:
					return false, ctx.Err()
				case broken(serr) && !errors.Is(serr, fs.ErrNotExist): // sem MLST o sumido vem sem resposta do servidor
					return false, transport.Lost(err)
				}
				return false, err
			}
		case try == maxTries || !errors.Is(err, transport.ErrShort):
			return grew, err
		}
		select {
		case <-time.After(time.Duration(try) * retryPause):
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
}

// fetch é uma tentativa; down diz que a falha é da rede, e não deste arquivo.
func (c *client) fetch(ctx context.Context, p string, want transport.Info, dst transport.Sink) (grew, down bool, err error) {
	w, err := transport.NewCapped(ctx, dst, want.Size)
	if err != nil {
		return false, false, err
	}
	rc, err := c.Read(ctx, p)
	if err != nil {
		return false, dropped(err) && !errors.Is(err, errCtrlChar), err
	}
	_, err = io.Copy(w, rc)
	cerr := rc.Close() // resposta 4xx/5xx no fim: quem decide é a contagem de bytes
	if err == nil && broken(cerr) {
		err = cerr
	}
	down = err != nil && !w.More && !errors.Is(err, transport.ErrSink)
	grew, err = w.Settle(want, err, func() (transport.Info, error) {
		i, err := c.Stat(ctx, p)
		down = dropped(err) && !errors.Is(err, fs.ErrNotExist)
		return i, err
	})
	return grew, down, err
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

func (c *client) Write(ctx context.Context, p string, r io.Reader, mode uint32) error {
	if err := checkPath(p); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmp := p + "." + hex.EncodeToString(rnd[:]) + ".deployer-tmp"
	cn, err := c.pool.get(ctx)
	if err != nil {
		return err
	}
	keep, err := c.write(ctx, cn, tmp, p, r, mode)
	c.pool.put(cn, err)
	if err != nil && !keep && broken(err) {
		c.removeTemp(tmp) // a conexão caiu: o temporário pode ter ficado no servidor
	}
	return err
}

// write envia para tmp, aplica o modo e renomeia. keep=true quando tmp guarda o único
// exemplar do conteúdo novo e por isso não deve ser apagado.
func (c *client) write(ctx context.Context, cn *conn, tmp, p string, r io.Reader, mode uint32) (keep bool, err error) {
	defer func() {
		if err != nil && !keep && !broken(err) {
			cn.Delete(tmp)
		}
	}()
	if err = cn.Stor(tmp, ctxReader{ctx, r}); err != nil {
		return false, err
	}
	if mode != 0 && !c.chmodOff.Load() {
		if err = c.siteChmod(ctx, tmp, mode, true); err != nil {
			return false, err
		}
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	if err = cn.Rename(tmp, p); err == nil {
		return false, nil
	}
	renameErr := err
	if broken(err) {
		return false, err
	}
	// servidor que recusa renomear por cima: apaga o destino e renomeia logo em seguida
	fi, serr := c.statConn(cn, p)
	if serr != nil {
		return false, renameErr
	}
	if fi.Dir {
		return false, fmt.Errorf("ftp: %s é uma pasta", p)
	}
	if err = cn.Delete(p); err != nil {
		return false, err
	}
	if err = cn.Rename(tmp, p); err != nil {
		return true, fmt.Errorf("ftp: %s foi removido e o rename falhou; o conteúdo novo ficou em %s: %w", p, tmp, err)
	}
	c.warn("rename não atômico: " + p)
	return false, nil
}

// removeTemp apaga um temporário órfão com uma conexão nova, sem depender do ctx da escrita.
func (c *client) removeTemp(tmp string) {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	cn, err := c.pool.get(ctx)
	if err != nil {
		return
	}
	err = cn.Delete(tmp)
	c.pool.put(cn, err)
}

// siteChmod aplica SITE CHMOD. Na escrita (o arquivo acabou de ser criado) qualquer recusa
// do servidor desliga o chmod e segue; em Chmod só "comando não suportado" desliga.
func (c *client) siteChmod(ctx context.Context, p string, mode uint32, inWrite bool) error {
	err := c.site.chmod(ctx, p, mode)
	var de *siteDialError
	if errors.As(err, &de) {
		var dte *textproto.Error
		if ctx.Err() != nil || !errors.As(de.err, &dte) || dte.Code < 400 || dte.Code >= 500 {
			return err // TLS, login recusado, rede: falha em vez de perder o modo em silêncio
		}
		// o servidor respondeu 4xx à sessão extra (ex.: 421, limite de conexões): o chmod degrada em vez de falhar o envio
		if c.chmodOff.CompareAndSwap(false, true) {
			c.warn("SITE CHMOD indisponível (a sessão de controle extra não abriu): as permissões não serão aplicadas neste alvo")
		}
		if inWrite {
			return nil
		}
		return transport.ErrUnsupported
	}
	var te *textproto.Error
	if !errors.As(err, &te) {
		return err
	}
	switch {
	case te.Code == 500 || te.Code == 501 || te.Code == 502 || te.Code == 504 || (inWrite && te.Code >= 500):
		if c.chmodOff.CompareAndSwap(false, true) {
			c.warn(fmt.Sprintf("SITE CHMOD recusado pelo servidor (%d): as permissões não serão aplicadas neste alvo", te.Code))
		}
		if inWrite {
			return nil
		}
		return transport.ErrUnsupported
	}
	return mapErr(err)
}

func (c *client) Chmod(ctx context.Context, p string, mode uint32) error {
	if err := checkPath(p); err != nil {
		return err
	}
	if c.chmodOff.Load() {
		return transport.ErrUnsupported
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.siteChmod(ctx, p, mode, false)
}

func (c *client) Mkdir(ctx context.Context, p string) error {
	if err := checkPath(p); err != nil {
		return err
	}
	cn, err := c.pool.get(ctx)
	if err != nil {
		return err
	}
	err = c.mkdirAll(ctx, cn, p)
	c.pool.put(cn, err)
	return err
}

func (c *client) mkdirAll(ctx context.Context, cn *conn, p string) error {
	p = path.Clean(p)
	if p == "/" || p == "." {
		return nil
	}
	err := cn.MakeDir(p)
	if err == nil || broken(err) {
		return err
	}
	// MKD falhou: ou já existe, ou falta algum pai. Cria do topo para baixo.
	cur := ""
	if strings.HasPrefix(p, "/") {
		cur = "/"
	}
	for _, part := range strings.Split(strings.Trim(p, "/"), "/") {
		if err := ctx.Err(); err != nil {
			return err
		}
		cur = path.Join(cur, part)
		err := cn.MakeDir(cur)
		if err == nil {
			continue
		}
		if broken(err) {
			return err
		}
		if fi, serr := c.statConn(cn, cur); serr == nil && fi.Dir {
			continue
		} else if serr == nil {
			return fmt.Errorf("ftp: %s existe e não é uma pasta", cur)
		}
		return err
	}
	return nil
}

func (c *client) Remove(ctx context.Context, p string) error {
	if err := checkPath(p); err != nil {
		return err
	}
	cn, err := c.pool.get(ctx)
	if err != nil {
		return err
	}
	err = c.remove(cn, p)
	c.pool.put(cn, err)
	return err
}

func (c *client) remove(cn *conn, p string) error {
	derr := cn.Delete(p)
	if derr == nil || broken(derr) {
		return derr
	}
	rerr := cn.RemoveDir(p)
	if rerr == nil || broken(rerr) {
		return rerr
	}
	if _, serr := c.statConn(cn, p); errors.Is(serr, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", fs.ErrNotExist, p)
	}
	return fmt.Errorf("%w; %w", derr, rerr)
}

// mapListErr é mapErr para LIST/MLSD, onde alguns servidores respondem 450 a uma pasta ausente.
func mapListErr(err error) error {
	var te *textproto.Error
	if errors.As(err, &te) && te.Code == 450 && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %w", fs.ErrNotExist, err)
	}
	return mapErr(err)
}

var errCtrlChar = errors.New("ftp: caminho com caractere de controle (CR, LF ou NUL) recusado")

// checkPath recusa caminhos que poderiam virar um segundo comando FTP.
func checkPath(p string) error {
	if strings.ContainsAny(p, "\r\n\x00") {
		return errCtrlChar
	}
	return nil
}

func (c *client) Create(context.Context, string, []byte) error { return transport.ErrUnsupported }

func (c *client) Rewrite(context.Context, string, []byte, func([]byte) bool) error {
	return transport.ErrUnsupported
}
