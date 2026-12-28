// Package transport define o contrato que todo destino (local, SFTP, FTP) cumpre.
// Os caminhos de transporte usam sempre "/", em qualquer sistema.
package transport

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// Info descreve uma entrada listada ou consultada.
type Info struct {
	Path         string // relativo à raiz listada, com "/"
	Dir, Symlink bool
	Special      bool // nem arquivo comum, nem pasta, nem link
	Size         int64
	MTime        time.Time
	HasMTime     bool
	Mode         uint32
	HasMode      bool
	UID, GID     int
	HasOwner     bool
}

// Caps declara o que o transporte sabe fazer.
type Caps struct {
	MTime, Chmod bool
	Parallel     int
}

type Transport interface {
	Caps() Caps
	// Home devolve a pasta do usuário no destino; ErrUnsupported quando não há.
	Home(ctx context.Context) (string, error)
	// List lista root recursivamente. Root ausente devolve vazio, sem erro.
	// prune devolve true para entradas (e, no caso de pasta, todo o conteúdo) a omitir; roda um por vez.
	List(ctx context.Context, root string, prune func(rel string, dir bool) bool) ([]Info, error)
	// Stat devolve fs.ErrNotExist (via errors.Is) quando p não existe.
	Stat(ctx context.Context, p string) (Info, error)
	// Follow é o Stat que segue p quando ele é um link; link quebrado é erro.
	Follow(ctx context.Context, p string) (Info, error)
	Read(ctx context.Context, p string) (io.ReadCloser, error)
	// Fetch copia para dst, em fluxo, o arquivo p listado como want, com até 3 tentativas (dst volta a
	// zero em cada uma) e nenhum byte além de want.Size. grew: o arquivo cresceu, e dst tem o trecho
	// listado. Erros: ErrLost, ErrSink, ErrShort, ErrSize, ErrChanged (mudou no meio) ou o do servidor.
	Fetch(ctx context.Context, p string, want Info, dst Sink) (grew bool, err error)
	// Write é atômico: grava <p>.<aleatório>.deployer-tmp (ver IsTemp) e renomeia. mode 0 = padrão do servidor.
	// A pasta pai precisa existir (use Mkdir antes).
	Write(ctx context.Context, p string, r io.Reader, mode uint32) error
	// Create grava p só se ele ainda não existe: fs.ErrExist quando existe, ErrUnsupported quando o destino
	// não garante isso. Não é atômico: outro processo pode ler o arquivo ainda vazio.
	Create(ctx context.Context, p string, data []byte) error
	// Rewrite abre p, passa o conteúdo a check e, se ele aceitar, grava data por cima pelo mesmo arquivo
	// aberto (ErrChanged se recusar, fs.ErrNotExist se p não existe). Não trunca nem recria: p nunca some,
	// e se outro apagar e recriar p no meio, o arquivo novo não é tocado. Para conteúdo pequeno e de
	// tamanho fixo. ErrUnsupported quando não há.
	Rewrite(ctx context.Context, p string, data []byte, check func(cur []byte) bool) error
	Chmod(ctx context.Context, p string, mode uint32) error // ErrUnsupported quando não há
	Mkdir(ctx context.Context, p string) error              // como MkdirAll
	Remove(ctx context.Context, p string) error             // arquivo, symlink ou pasta vazia
	Close() error
}

// Runner executa um comando no destino. err é só falha de transporte;
// código de saída diferente de 0 vem em exit, com err == nil.
type Runner interface {
	Run(ctx context.Context, cmd string, stdout, stderr io.Writer) (exit int, err error)
}

// Linker é do destino que sabe criar links simbólicos.
type Linker interface {
	// Link faz p ser um link para to, no lugar do link que houver ali; fs.ErrExist se p for outra coisa.
	Link(ctx context.Context, to, p string) error
	Readlink(ctx context.Context, p string) (string, error)
	// Rename nunca substitui: fs.ErrExist se to já existe.
	Rename(ctx context.Context, from, to string) error
}

// Owner é do destino que sabe trocar o dono. -1 deixa o usuário ou o grupo como está.
// Com o login root e pastas de outra conta, essa conta pode trocar um item por um link durante o push.
type Owner interface {
	// Chown troca o dono de rel dentro de root (que pode ser um link). rel ser um link, ou passar por um, é erro.
	Chown(ctx context.Context, root, rel string, uid, gid int) error
	// WriteAs é o Write de rel dentro de root com o dono e o modo dados ao temporário ainda aberto, antes de
	// renomear, e não pelo caminho. No local, o envio não passa por pasta que seja link; no SFTP o temporário é
	// aberto e renomeado pelo caminho, e uma pasta trocada por link o desvia. Recusa da troca não perde o envio: o arquivo sobe sem setuid e setgid, e o motivo vem em refused.
	WriteAs(ctx context.Context, root, rel string, r io.Reader, mode uint32, uid, gid int) (refused, err error)
}

// RootChmoder é do destino (local no Linux) que muda o modo de rel dentro de root (que pode ser um link) sem
// seguir link: rel ser um, ou passar por um, é erro.
type RootChmoder interface {
	ChmodIn(ctx context.Context, root, rel string, mode uint32) error
}

var (
	ErrUnsupported = errors.New("unsupported")
	ErrChanged     = errors.New("o conteúdo mudou")
)

// IsTemp diz se o nome (ou caminho) é um temporário de Write: <nome>.<hex ou dígitos>.deployer-tmp.
// Fora de um Write em andamento é um órfão de envio interrompido.
func IsTemp(p string) bool {
	rest, ok := strings.CutSuffix(path.Base(p), ".deployer-tmp")
	i := strings.LastIndexByte(rest, '.')
	if !ok || i < 1 || i == len(rest)-1 {
		return false
	}
	return strings.Trim(rest[i+1:], "0123456789abcdef") == ""
}

// TempName é um nome novo de temporário para p, na mesma pasta.
func TempName(p string) string {
	var rnd [8]byte
	rand.Read(rnd[:]) // nunca devolve erro
	return p + "." + hex.EncodeToString(rnd[:]) + ".deployer-tmp"
}

// IsAbs diz se p é absoluto no destino ou nesta máquina: num alvo local no Windows, "C:/x" não passa em path.IsAbs.
func IsAbs(p string) bool { return path.IsAbs(p) || filepath.IsAbs(filepath.FromSlash(p)) }

// Join une elementos de caminho de transporte (sempre "/"). Um "//" inicial (e não "///") fica:
// é a raiz UNC de um alvo local no Windows (//nas/share), que path.Join reduziria a "/".
func Join(elem ...string) string {
	j := path.Join(elem...)
	for _, e := range elem {
		if e != "" {
			if strings.HasPrefix(e, "//") && !strings.HasPrefix(e, "///") && !strings.HasPrefix(j, "//") {
				j = "/" + j
			}
			break
		}
	}
	return j
}

// IsSpecial diz se m não é arquivo comum, pasta nem link (dispositivo, fifo, socket, junction do Windows).
func IsSpecial(m fs.FileMode) bool { return m.Type()&^(fs.ModeDir|fs.ModeSymlink) != 0 }

// UnixMode converte um fs.FileMode nos bits unix 07777 (permissões + setuid 04000, setgid 02000, sticky 01000).
func UnixMode(m fs.FileMode) uint32 {
	u := uint32(m.Perm())
	if m&fs.ModeSetuid != 0 {
		u |= 0o4000
	}
	if m&fs.ModeSetgid != 0 {
		u |= 0o2000
	}
	if m&fs.ModeSticky != 0 {
		u |= 0o1000
	}
	return u
}

// FileMode é o inverso de UnixMode.
func FileMode(u uint32) fs.FileMode {
	m := fs.FileMode(u & 0o777)
	if u&0o4000 != 0 {
		m |= fs.ModeSetuid
	}
	if u&0o2000 != 0 {
		m |= fs.ModeSetgid
	}
	if u&0o1000 != 0 {
		m |= fs.ModeSticky
	}
	return m
}

const maxRel = 4096

// NoEntry diz que name, vindo da listagem de uma pasta, não é o de nenhuma entrada dela. Vazio, "." e ".." não
// fazem o caminho crescer, e uma pasta assim, contendo ela mesma, nunca chegaria ao teto de TooDeep.
func NoEntry(name string) bool {
	return name == "" || name == "." || name == ".." || strings.Contains(name, "/")
}

// TooDeep barra, na listagem recursiva, o servidor cujas pastas se repetem sem fim.
func TooDeep(rel string) error {
	if len(rel) <= maxRel {
		return nil
	}
	top, _, _ := strings.Cut(rel, "/")
	return fmt.Errorf("listagem: caminho com mais de %d bytes abaixo de %.80q; o servidor está repetindo pastas sem fim?", maxRel, top)
}

// HeadReader é do transporte cujo Read guarda o arquivo inteiro antes de devolver: ReadHead para em max bytes,
// o que um io.LimitReader por fora já não faria.
type HeadReader interface {
	ReadHead(ctx context.Context, p string, max int64) (io.ReadCloser, error)
}
