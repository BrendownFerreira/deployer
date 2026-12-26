package pull

import (
	"io/fs"
	"path"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

type Action string

const (
	Download Action = "download"
	Verify   Action = "verify"
	Conflict Action = "conflict"
	Refused  Action = "refused"
	Same     Action = "same"
)

// Item é um arquivo da origem e o que fazer com ele.
type Item struct {
	Remote transport.Info // como veio na listagem; Path relativo à origem
	Local  fs.FileInfo    // medido por Lstat no plano; nil = não existe
	Action Action
	Force  bool   // --force: conflict coberto (Action vira Download), ou verify que pode sobrescrever
	Reason string // conflict e refused
}

// Rec é o que o registro guarda de um arquivo já trazido.
type Rec struct {
	Size       int64     `json:"size"`  // no servidor, da listagem
	MTime      time.Time `json:"mtime"` // idem; zero quando o alvo não informa
	LocalSize  int64     `json:"local_size"`
	LocalMTime time.Time `json:"local_mtime"`
}

// Classify aplica a tabela da §7 de docs/design/pull.md. rec nil = sem registro.
func Classify(remote transport.Info, local fs.FileInfo, rec *Rec) Item {
	it := Item{Remote: remote, Local: local}
	switch {
	case remote.Size < 0:
		it.Action, it.Reason = Refused, transport.ErrSize.Error()
	case local == nil:
		it.Action = Download
	case !local.Mode().IsRegular():
		it.Action, it.Reason = Conflict, "existe aqui e não é um arquivo comum; mova ou apague o que está no caminho"
	case rec != nil && rec.LocalSize == local.Size() && rec.LocalMTime.Equal(local.ModTime()):
		it.Action = Download
		if rec.Size == remote.Size && (!remote.HasMTime || rec.MTime.Equal(remote.MTime)) {
			it.Action = Same
		}
	case remote.Size == local.Size():
		it.Action = Verify
	case rec != nil:
		it.Action, it.Reason = Conflict, "alterado aqui desde o último pull"
	default:
		it.Action, it.Reason = Conflict, "existe aqui, sem registro e com outro tamanho"
	}
	return it
}

// Estados de uma origem (§11).
const (
	StateOK    = "ok"
	StateHook  = "created_by_hook"
	StateError = "error"
)

// Source é uma origem lida do servidor e classificada.
type Source struct {
	Cfg        *config.PullSource
	State      string
	Err        error  // com StateError
	File       bool   // a origem é um arquivo: To é o arquivo, não uma pasta
	ByPath     bool   // pedida só por caminho
	Items      []Item // o que foi pedido, em ordem de caminho, com os Same e os Refused
	AvailFiles int    // tudo o que há depois do exclude
	AvailBytes int64
	Left       int      // arquivos que latest deixou de fora
	Skipped    []string // links e arquivos especiais dentro do pedido
}

// From é o caminho de rel no servidor; root é o path do alvo.
func (s *Source) From(root, rel string) string {
	if s.File {
		return transport.Join(root, s.Cfg.Path)
	}
	return transport.Join(root, s.Cfg.Path, rel)
}

// Dir é a pasta que OpenDest abre, relativa ao projeto.
func (s *Source) Dir() string {
	if s.File {
		return path.Dir(s.Cfg.To)
	}
	return s.Cfg.To
}

// Name é o nome de rel dentro de Dir.
func (s *Source) Name(rel string) string {
	if s.File {
		return path.Base(s.Cfg.To)
	}
	return rel
}

// Local é o caminho de rel relativo ao projeto.
func (s *Source) Local(rel string) string {
	if s.File {
		return s.Cfg.To
	}
	return path.Join(s.Cfg.To, rel)
}
