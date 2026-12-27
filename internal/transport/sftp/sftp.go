// Package sftp é o transporte SFTP: cadeia de autenticação do design §5.3 e known_hosts obrigatório.
package sftp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/hooks"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// Options ajusta o Dial. Os zeros são os padrões de produção; os campos existem para teste e para flags.
type Options struct {
	AcceptNewHost  bool                // grava hosts desconhecidos no known_hosts (nunca ignora a verificação)
	KnownHostsPath string              // padrão <HomeDir>/.ssh/known_hosts
	Getenv         func(string) string // padrão os.Getenv
	HomeDir        string              // padrão os.UserHomeDir(); de onde vêm as chaves padrão
	NoAgent        bool                // não consulta o agente SSH
	Stall          time.Duration       // conexão sem nenhum tráfego por esse tempo é dada como morta; padrão 60s
	Reconnect      time.Duration       // por quanto tempo tentar refazer uma conexão perdida; padrão 60s
	Warn           func(string)        // avisos sem segredo; padrão: Warnings() do transporte
}

const (
	dialTimeout  = 15 * time.Second
	posixRenameX = "posix-rename@openssh.com"
	createExcl   = os.O_CREATE | os.O_EXCL | os.O_WRONLY // um symlink plantado no nome não redireciona a escrita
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
	if o.Stall == 0 {
		o.Stall = defaultStall
	}
	if o.Reconnect == 0 {
		o.Reconnect = defaultReconnect
	}
	if tg.Host == "" || tg.User == "" {
		return nil, errors.New("sftp: host e user são obrigatórios")
	}
	methods, closers, err := buildAuth(tg, o)
	if err != nil {
		return nil, err
	}
	port := tg.Port
	if port == 0 {
		port = 22
	}
	s := &client{
		o: o, addr: net.JoinHostPort(tg.Host, strconv.Itoa(port)), closers: closers,
		cfg:  &ssh.ClientConfig{User: tg.User, Auth: methods},
		caps: transport.Caps{MTime: true, Chmod: true, Parallel: max(tg.Concurrency, 1)},
	}
	if s.cur, err = s.open(ctx); err != nil {
		for _, c := range closers {
			c.Close()
		}
		return nil, err
	}
	s.warns = warns
	return s, nil
}

// connect faz TCP + handshake respeitando ctx e um prazo; o prazo sai depois do handshake.
func connect(ctx context.Context, addr string, cfg *ssh.ClientConfig) (*ssh.Client, *watched, error) {
	conn, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	dl := time.Now().Add(2 * dialTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(dl) {
		dl = d
	}
	conn.SetDeadline(dl)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	w := &watched{Conn: conn}
	w.touch()
	sc, chans, reqs, err := ssh.NewClientConn(w, addr, cfg)
	if !stop() { // ctx cancelado no meio: devolve o motivo, não "use of closed network connection"
		err = ctx.Err()
	}
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	conn.SetDeadline(time.Time{})
	return ssh.NewClient(sc, chans, reqs), w, nil
}

type client struct {
	o       Options
	addr    string
	cfg     *ssh.ClientConfig // sem HostKeyCallback: cada conexão confere a chave de novo (ver open)
	closers []io.Closer
	caps    transport.Caps

	mu     sync.Mutex // protege tudo abaixo; fica preso enquanto a conexão é refeita
	cur    *link
	dead   error // desistiu de refazer a conexão
	closed bool
	redone bool
	warns  []string

	noShell atomic.Bool // Chown já viu que o servidor não roda o script
}

// errNoExec: o servidor recusa pedidos de comando.
var errNoExec = errors.New("sftp: o servidor não executa comandos")

func (s *client) Caps() transport.Caps { return s.caps }

// Warnings devolve os avisos do Dial e o de conexão refeita (sem segredos).
func (s *client) Warnings() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.warns)
}

func (s *client) Home(ctx context.Context) (home string, err error) {
	err = s.do(ctx, func(l *link) error {
		home, err = l.c.RealPath(".")
		return err
	})
	return home, err
}

func (s *client) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	var err error
	if !s.cur.isGone() {
		err = s.cur.close()
	}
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
	i := transport.Info{
		Path: rel, Dir: fi.IsDir(), Symlink: fi.Mode()&fs.ModeSymlink != 0, Special: transport.IsSpecial(fi.Mode()),
		Size: fi.Size(), MTime: fi.ModTime(), HasMTime: true,
		Mode: transport.UnixMode(fi.Mode()), HasMode: true,
	}
	if st, ok := fi.Sys().(*sftp.FileStat); ok {
		i.UID, i.GID, i.HasOwner = int(st.UID), int(st.GID), true
	}
	return i
}

// List recomeça do zero quando a conexão cai no meio. A consulta final prova que ela estava viva até o
// fim: a biblioteca devolve uma pasta pela metade, sem erro, se a queda pega o envio de um pedido.
func (s *client) List(ctx context.Context, root string, prune func(string, bool) bool) ([]transport.Info, error) {
	var out []transport.Info
	err := s.do(ctx, func(l *link) (err error) {
		if out, err = l.walk(ctx, root, prune, s.caps.Parallel); err != nil {
			return err
		}
		_, err = l.c.RealPath(".")
		return alive(err)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// folder é o que uma pasta tem; kids[i] é o conteúdo de infos[i], quando ela é pasta.
type folder struct {
	infos []transport.Info
	kids  map[int]*folder
}

func (f *folder) flat(out []transport.Info) []transport.Info {
	for i, e := range f.infos {
		out = append(out, e)
		if k := f.kids[i]; k != nil {
			out = k.flat(out)
		}
	}
	return out
}

// walk lê até conc pastas ao mesmo tempo, na mesma conexão: cada uma custa várias idas e voltas, e a espera
// por elas é quase todo o tempo. O prune roda um por vez, e a ordem é a de quem lê uma pasta por vez.
// A última pasta achada é a próxima a ser lida: um servidor com pastas sem fim chega logo ao teto de TooDeep.
func (l *link) walk(ctx context.Context, root string, prune func(string, bool) bool, conc int) ([]transport.Info, error) {
	ctx, stop := context.WithCancelCause(ctx) // o 1º erro para as outras leituras
	defer stop(nil)
	type job struct {
		dir, rel string
		f        *folder
	}
	top := &folder{}
	todo, busy := []job{{root, "", top}}, 0
	var mu sync.Mutex // todo, busy e prune
	more := sync.NewCond(&mu)
	// add guarda o que a pasta de j tem e empilha as subpastas
	add := func(j job, entries []fs.FileInfo) error {
		first := len(todo)
		for _, fi := range entries {
			if ctx.Err() != nil {
				return nil
			}
			if transport.NoEntry(fi.Name()) {
				continue
			}
			r := path.Join(j.rel, fi.Name())
			if prune != nil && prune(r, fi.IsDir()) {
				continue
			}
			if err := transport.TooDeep(r); err != nil {
				return err
			}
			j.f.infos = append(j.f.infos, info(r, fi))
			if fi.IsDir() {
				k := &folder{}
				if j.f.kids == nil {
					j.f.kids = map[int]*folder{}
				}
				j.f.kids[len(j.f.infos)-1] = k
				todo = append(todo, job{path.Join(j.dir, fi.Name()), r, k})
			}
		}
		slices.Reverse(todo[first:])
		return nil
	}
	var wg sync.WaitGroup
	for range conc {
		wg.Go(func() {
			mu.Lock()
			defer mu.Unlock()
			for {
				for len(todo) == 0 && busy > 0 {
					more.Wait()
				}
				if len(todo) == 0 || ctx.Err() != nil {
					return
				}
				j := todo[len(todo)-1]
				todo = todo[:len(todo)-1]
				busy++
				mu.Unlock()
				entries, err := l.c.ReadDir(j.dir)
				mu.Lock()
				busy--
				if err = mapErr(err); j.rel == "" && errors.Is(err, fs.ErrNotExist) {
					err = nil // raiz ausente: vazio
				} else if err == nil {
					err = add(j, entries)
				}
				if err != nil {
					stop(err)
				}
				more.Broadcast()
			}
		})
	}
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	return top.flat(nil), nil
}

func (s *client) Stat(ctx context.Context, p string) (transport.Info, error) {
	var fi fs.FileInfo
	err := s.do(ctx, func(l *link) (err error) {
		fi, err = l.c.Lstat(p)
		return err
	})
	if err != nil {
		return transport.Info{}, mapErr(err)
	}
	return info(p, fi), nil
}

func (s *client) Follow(ctx context.Context, p string) (transport.Info, error) {
	var fi fs.FileInfo
	err := s.do(ctx, func(l *link) (err error) {
		fi, err = l.c.Stat(p)
		return err
	})
	if err != nil {
		return transport.Info{}, mapErr(err)
	}
	return info(p, fi), nil
}

func (s *client) Fetch(ctx context.Context, p string, want transport.Info, dst transport.Sink) (grew bool, err error) {
	err = s.do(ctx, func(l *link) (err error) {
		grew, err = l.fetch(ctx, p, want, dst)
		return err
	})
	if ctx.Err() != nil {
		err = ctx.Err() // o motivo, não o "connection lost" que o cancelamento provocou
	}
	return grew, err
}

// blocks percebe o servidor que devolve blocos menores que o pedido: o WriteTo pula o resto de cada um, sem
// erro. Só o último bloco pode ser curto, e depois do tamanho listado (want) nada mais conta: o arquivo pode
// ter crescido entre dois pedidos. No modo sequencial (arquivo de um bloco só) a posição do arquivo
// acompanha o que chegou.
type blocks struct {
	w          io.Writer
	want, seen int64
	short, gap bool
}

func (b *blocks) Write(p []byte) (int, error) {
	b.gap = b.gap || b.short
	b.seen += int64(len(p))
	b.short = len(p) < 32<<10 && b.seen < b.want // 32 KB é o tamanho de bloco padrão do pkg/sftp
	return b.w.Write(p)
}

func (l *link) fetch(ctx context.Context, p string, want transport.Info, dst transport.Sink) (bool, error) {
	stop := context.AfterFunc(ctx, func() { l.ssh.Close() }) // só fechar a conexão solta um pedido sem resposta
	defer stop()
	w, err := transport.NewCapped(ctx, dst, want.Size)
	if err != nil {
		return false, err
	}
	f, err := l.c.Open(p)
	if err != nil {
		return false, mapErr(err)
	}
	defer f.Close()
	b := &blocks{w: w, want: want.Size}
	_, err = f.WriteTo(b) // vários blocos de uma vez
	if pos, serr := f.Seek(0, io.SeekCurrent); serr == nil && b.gap && pos != b.seen {
		return false, errors.New("o servidor SFTP devolve menos bytes que o pedido por bloco; esta leitura não é atendida")
	}
	return w.Settle(want, err, func() (transport.Info, error) {
		fi, err := l.c.Stat(p) // segue o link: a origem pode ser um link para o arquivo
		if err != nil {
			return transport.Info{}, mapErr(err)
		}
		return info(p, fi), nil
	})
}

// Read traz o arquivo inteiro para a memória (só o estado do deployer passa por aqui), para poder
// recomeçar se a conexão cair no meio. O Stat final prova que ela não caiu (ver List).
func (s *client) Read(ctx context.Context, p string) (io.ReadCloser, error) {
	return s.ReadHead(ctx, p, math.MaxInt64)
}

func (s *client) ReadHead(ctx context.Context, p string, max int64) (io.ReadCloser, error) {
	var b []byte
	err := s.do(ctx, func(l *link) error {
		f, err := l.c.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		if b, err = io.ReadAll(io.LimitReader(ctxReader{ctx, f}, max)); err != nil {
			return err
		}
		_, err = f.Stat()
		return alive(err)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return io.NopCloser(bytes.NewReader(b)), nil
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

// Write recomeça do início quando a conexão cai no meio, se r souber voltar (io.Seeker).
func (s *client) Write(ctx context.Context, p string, r io.Reader, mode uint32) error {
	_, err := s.write(ctx, p, r, mode, nil)
	return err
}

// WriteAs: dono e modo vão pelo arquivo aberto (FSETSTAT).
func (s *client) WriteAs(ctx context.Context, root, rel string, r io.Reader, mode uint32, uid, gid int) (refused, err error) {
	p := transport.Join(root, rel)
	return s.write(ctx, p, r, mode, &[2]int{uid, gid})
}

func (s *client) write(ctx context.Context, p string, r io.Reader, mode uint32, own *[2]int) (refused, err error) {
	sk, _ := r.(io.Seeker)
	var start int64
	if sk != nil {
		var err error
		if start, err = sk.Seek(0, io.SeekCurrent); err != nil {
			sk = nil
		}
	}
	var last error
	var tmp string
	err = s.do(ctx, func(l *link) error {
		if last != nil {
			l.c.Remove(tmp) // o temporário da tentativa anterior
			if sk == nil {
				return nil
			}
			if _, err := sk.Seek(start, io.SeekStart); err != nil {
				return nil
			}
		}
		tmp = transport.TempName(p)
		refused, last = l.write(ctx, tmp, p, r, mode, own)
		return last
	})
	if err == nil {
		err = last
	}
	return refused, err
}

// write: com own, o temporário troca de dono ainda aberto, e nada vai pelo caminho dele, que outra conta pode
// ter trocado por um link.
func (l *link) write(ctx context.Context, tmp, p string, r io.Reader, mode uint32, own *[2]int) (refused, err error) {
	f, err := l.c.OpenFile(tmp, createExcl)
	if err != nil {
		return nil, mapErr(err)
	}
	closed := false
	defer func() {
		if err != nil {
			if !closed {
				f.Close()
			}
			l.c.Remove(tmp)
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
		if cerr != nil && own == nil {
			cerr = l.c.Chmod(tmp, 0o600)
		}
		if cerr != nil && mode != 0 {
			return nil, cerr
		}
		restricted = cerr == nil
	}
	if _, err = io.Copy(f, ctxReader{ctx, r}); err != nil {
		return nil, err
	}
	if own != nil {
		if refused, err = chownFile(f, own[0], own[1]); err != nil {
			return nil, err
		}
		if refused != nil {
			final &^= fs.ModeSetuid | fs.ModeSetgid
		}
	}
	if restricted || mode != 0 {
		// alguns servidores recusam FSETSTAT (pelo handle) e aceitam SETSTAT (pelo caminho)
		// com dono, essa recusa falha o envio do arquivo: ir pelo caminho reabriria a corrida do link
		if err = f.Chmod(final); err != nil && own == nil {
			err = l.c.Chmod(tmp, final)
		}
		if err != nil {
			return nil, err
		}
	}
	closed = true
	if err = f.Close(); err != nil {
		return nil, err
	}
	return refused, l.rename(tmp, p)
}

// chownFile troca o dono do arquivo aberto. O setstat exige os dois números, e o -1 é completado com o atual.
// refused é a resposta do servidor; err é não dar para seguir.
func chownFile(f *sftp.File, uid, gid int) (refused, err error) {
	if uid < 0 || gid < 0 {
		fi, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if uid, gid, err = fill(fi, uid, gid); err != nil {
			return nil, err
		}
	}
	if err := f.Chown(uid, gid); netErr(err) {
		return nil, err
	} else {
		return err, nil
	}
}

// fill completa o -1 com o dono que fi informa.
func fill(fi fs.FileInfo, uid, gid int) (int, int, error) {
	st, ok := fi.Sys().(*sftp.FileStat)
	if !ok {
		return 0, 0, transport.ErrUnsupported
	}
	if uid < 0 {
		uid = int(st.UID)
	}
	if gid < 0 {
		gid = int(st.GID)
	}
	return uid, gid, nil
}

func (l *link) rename(from, to string) error {
	if l.posixRename {
		return l.c.PosixRename(from, to)
	}
	if fi, err := l.c.Lstat(to); err == nil {
		if fi.IsDir() {
			return fmt.Errorf("%s é uma pasta", to)
		}
		if err := l.c.Remove(to); err != nil { // janela não atômica, só sem posix-rename
			return err
		}
	}
	return l.c.Rename(from, to)
}

// Link cria o link com outro nome e o renomeia: o caminho nunca fica sem nada, se o servidor tem posix-rename.
func (s *client) Link(ctx context.Context, to, p string) error {
	tmp := ""
	return s.do(ctx, func(l *link) error {
		if tmp != "" { // o da tentativa que perdeu a conexão
			l.c.Remove(tmp)
		}
		if fi, err := l.c.Lstat(p); err == nil {
			if fi.Mode()&fs.ModeSymlink == 0 {
				return fmt.Errorf("%w: %s", fs.ErrExist, p)
			}
			if cur, err := l.c.ReadLink(p); err == nil && cur == to {
				return nil
			}
		}
		tmp = transport.TempName(p)
		err := l.c.Symlink(to, tmp)
		if err == nil { // há servidor que lê os dois argumentos na ordem inversa, e cria em to um link para tmp
			if cur, rerr := l.c.ReadLink(to); rerr == nil && cur == tmp {
				l.c.Remove(to)
				return errors.New("este servidor recebe os dados do link na ordem trocada, e o link não foi criado")
			}
			var cur string
			if cur, err = l.c.ReadLink(tmp); err == nil && cur != to {
				err = fmt.Errorf("o servidor criou o link para %q", cur)
			}
		}
		if err == nil {
			err = l.rename(tmp, p)
		}
		if err != nil {
			l.c.Remove(tmp)
		}
		return mapErr(err)
	})
}

func (s *client) Readlink(ctx context.Context, p string) (to string, err error) {
	err = s.do(ctx, func(l *link) (err error) {
		to, err = l.c.ReadLink(p)
		return mapErr(err)
	})
	return to, err
}

func (s *client) Rename(ctx context.Context, from, to string) error {
	again := false
	return s.do(ctx, func(l *link) error {
		_, ferr := l.c.Lstat(from)
		if _, err := l.c.Lstat(to); err == nil {
			if again && errors.Is(ferr, fs.ErrNotExist) { // a tentativa que perdeu a resposta já tinha renomeado
				return nil
			}
			return fmt.Errorf("%w: %s", fs.ErrExist, to)
		}
		if ferr != nil {
			return mapErr(ferr)
		}
		again = true
		return mapErr(l.c.Rename(from, to))
	})
}

func (s *client) Chmod(ctx context.Context, p string, mode uint32) error {
	return mapErr(s.do(ctx, func(l *link) error { return l.c.Chmod(p, transport.FileMode(mode)) }))
}

// chownMark é a primeira linha de chownScript: prova de que há um shell do outro lado.
const chownMark = "deployer-chown"

// chownScript troca o dono de "$3" na pasta "$2" da raiz "$1". Entra na pasta e confere onde está: daí em diante um
// link posto no caminho não desvia o chown, que roda no nome, sem seguir link. O "x" guarda a quebra de linha
// que um nome de pasta tenha no fim. Uma linha só e sem exclamação: o login pode ser csh ou tcsh, que não
// repassam isso intacto ao sh -c.
const chownScript = `printf '%s\n' ` + chownMark + `; ` +
	`LC_ALL=C; export LC_ALL; unset CDPATH; ` +
	`cd -P -- "$1" || exit 1; ` +
	`r=$(pwd -P && echo x) || exit 1; r=${r%??}; want=$r; ` +
	`[ "$2" = . ] || want=${r%/}/$2; ` +
	`cd -P -- "./$2" || exit 1; ` +
	`d=$(pwd -P && echo x) || exit 1; ` +
	`[ "${d%??}" = "$want" ] || { echo 'há um link no caminho: o dono não é trocado' >&2; exit 1; }; ` +
	`[ -L "./$3" ] && { echo 'é um link: o dono não é trocado' >&2; exit 1; }; ` +
	`exec chown -h -- "$4" "./$3"`

// Chown troca o dono por um comando (chownScript). Depois da marca, a falha é do item e não há outro caminho:
// quem ataca provocaria a queda.
func (s *client) Chown(ctx context.Context, root, rel string, uid, gid int) error {
	if !s.noShell.Load() {
		spec := ""
		if uid >= 0 {
			spec = strconv.Itoa(uid)
		}
		if gid >= 0 {
			spec += ":" + strconv.Itoa(gid)
		}
		cmd := "sh -c " + hooks.Quote(chownScript) + " sh"
		for _, a := range []string{root, path.Dir(rel), path.Base(rel), spec} {
			cmd += " " + hooks.Quote(a)
		}
		var out, errb bytes.Buffer
		exit, err := s.Run(ctx, cmd, &out, &errb)
		marked := strings.Contains(out.String(), chownMark+"\n")
		switch {
		case err != nil && (marked || !errors.Is(err, errNoExec)):
			return err
		case marked && exit == 0:
			return nil
		case !marked && err == nil && exit != 0 && exit != 1: // nologin e /bin/false saem com 1
			return fmt.Errorf("chown por comando saiu com %d sem rodar: %s", exit, strings.TrimSpace(errb.String()))
		case marked:
			msg := strings.ReplaceAll(strings.TrimSpace(errb.String()), "\n", "; ")
			if msg == "" {
				msg = fmt.Sprintf("chown saiu com %d", exit)
			}
			if strings.Contains(msg, "Operation not permitted") || strings.Contains(msg, "Permission denied") {
				return fmt.Errorf("%s: %w", msg, fs.ErrPermission)
			}
			return errors.New(msg)
		}
		s.noShell.Store(true)
	}
	// shortcut: sem shell, o setstat vai pelo caminho e segue links. Entre o Lstat e ele, quem é dono de uma pasta
	// do caminho pode trocar o item por um link; o protocolo SFTP não tem como prender a pasta.
	p := transport.Join(root, rel)
	return mapErr(s.do(ctx, func(l *link) error {
		fi, err := l.c.Lstat(p)
		if err != nil {
			return err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s é um link: o dono não é trocado", p)
		}
		u, g, err := fill(fi, uid, gid)
		if err != nil {
			return err
		}
		return l.c.Chown(p, u, g)
	}))
}

func (s *client) Mkdir(ctx context.Context, p string) error {
	return s.do(ctx, func(l *link) error { return l.c.MkdirAll(p) })
}

func (s *client) Remove(ctx context.Context, p string) error {
	again := false
	return s.do(ctx, func(l *link) error {
		err := mapErr(l.c.Remove(p))
		if again && errors.Is(err, fs.ErrNotExist) { // a tentativa que perdeu a resposta já tinha apagado
			return nil
		}
		again = true
		return err
	})
}

// Run executa cmd numa nova sessão SSH da mesma conexão, sem pseudo-terminal.
// Cancelar o contexto fecha a sessão. O comando nunca é repetido: só a abertura da sessão refaz a conexão. Exit != 0 volta em exit, com err nil.
func (s *client) Run(ctx context.Context, cmd string, stdout, stderr io.Writer) (int, error) {
	if err := ctx.Err(); err != nil { // cancelado: o comando não pode chegar ao servidor
		return -1, err
	}
	var sess *ssh.Session
	err := s.do(ctx, func(l *link) (err error) {
		sess, err = l.ssh.NewSession()
		var oc *ssh.OpenChannelError
		if errors.As(err, &oc) && oc.Reason == ssh.Prohibited {
			err = fmt.Errorf("%w: %w", errNoExec, err)
		}
		return err
	})
	if err != nil {
		return -1, err
	}
	defer sess.Close()
	sess.Stdout, sess.Stderr = stdout, stderr
	if err := sess.Start(cmd); err != nil {
		if !netErr(err) { // o servidor recusou o pedido: não roda comandos
			err = fmt.Errorf("%w: %w", errNoExec, err)
		}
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
