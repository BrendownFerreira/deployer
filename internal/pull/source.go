package pull

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/match"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// Ask é o que a linha de comando pediu de uma origem; o valor zero é a origem inteira.
type Ask struct {
	Whole bool
	Paths []string
}

// ParseAsks separa os argumentos "origem[/caminho]": names na ordem em que aparecem.
func ParseAsks(args []string) (names []string, asks map[string]Ask) {
	asks = map[string]Ask{}
	for _, arg := range args {
		name, rel, _ := strings.Cut(strings.TrimRight(arg, "/"), "/")
		a, seen := asks[name]
		if !seen {
			names = append(names, name)
		}
		if rel == "" {
			a.Whole = true
		} else if !slices.Contains(a.Paths, rel) {
			a.Paths = append(a.Paths, rel)
		}
		asks[name] = a
	}
	return names, asks
}

// Params é o que Read precisa além da origem. Root é o path do alvo; Project, a pasta do deployer.json.
type Params struct {
	T             transport.Transport
	Root, Project string
	Ask           Ask
	All, Force    bool
	Reg           *Registry
}

// AddBytes soma um tamanho que veio do servidor: negativo não conta, e o total para no máximo em vez de estourar.
func AddBytes(total, size int64) int64 { return total + min(max(size, 0), math.MaxInt64-total) }

// within: p é dir, ou está dentro dele, por segmento inteiro.
func within(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// Read lê a origem src no servidor e a classifica, sem criar nada. A falha, também ErrLost e
// cancelamento, vem em State e Err.
func Read(ctx context.Context, p Params, src *config.PullSource) *Source {
	s := &Source{Cfg: src, State: StateOK, ByPath: !p.Ask.Whole && len(p.Ask.Paths) > 0}
	if err := s.read(ctx, p); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err() // o SFTP cancelado no List ou no Follow devolve o erro cru da conexão
		}
		s.State, s.Err = StateError, err
	}
	return s
}

func (s *Source) read(ctx context.Context, p Params) error {
	full := transport.Join(p.Root, s.Cfg.Path)
	info, err := p.T.Follow(ctx, full)
	if errors.Is(err, fs.ErrNotExist) {
		switch _, serr := p.T.Stat(ctx, full); {
		case serr == nil:
			return fmt.Errorf("link quebrado no servidor: %w", err)
		case !errors.Is(serr, fs.ErrNotExist):
			return serr
		case len(s.Cfg.Hooks.Local.Before)+len(s.Cfg.Hooks.Remote.Before) > 0:
			s.State = StateHook
			return nil
		}
		return errors.New("não existe no servidor")
	}
	if err != nil {
		return err
	}
	if info.Special {
		return errors.New("não é arquivo nem pasta")
	}
	s.File = !info.Dir

	var list []transport.Info
	// Mapas, e não listas: o List do SFTP recomeça quando a conexão cai e chama o prune outra vez.
	excluded, refused := map[string]bool{}, map[string]transport.Info{}
	if s.File {
		info.Path = path.Base(s.Cfg.Path)
		list = []transport.Info{info}
	} else {
		m, err := match.NewBare(s.Cfg.Exclude)
		if err != nil {
			return err
		}
		list, err = p.T.List(ctx, full, func(rel string, dir bool) bool {
			switch {
			case !dir && transport.IsTemp(rel):
			case m.Excluded(rel, dir):
				excluded[rel] = true
			case dir && Refuse(rel) != "":
				refused[rel] = transport.Info{Path: rel, Dir: true}
			default:
				return false
			}
			return true
		})
		if err != nil {
			return err
		}
		// só o local tem: o que ele lista pode estar atrasado, e latest ordena pela data
		if r, ok := p.T.(interface {
			Refresh(ctx context.Context, root string, infos []transport.Info) ([]transport.Info, error)
		}); ok {
			if list, err = r.Refresh(ctx, full, list); err != nil {
				return err
			}
		}
	}
	for _, i := range refused {
		list = append(list, i)
	}

	times := map[string]int{} // nome repetido só vem de um servidor fora do comum: não se sabe qual dos dois vale
	for _, i := range list {
		times[i.Path]++
	}
	repeated := map[string]bool{} // os arquivos repetidos já vistos
	whole := !s.ByPath
	found := map[string]bool{} // caminhos pedidos que casaram com algo
	asked := func(rel string) (ok bool) {
		for _, a := range p.Ask.Paths {
			if within(rel, a) {
				found[a], ok = true, true
			}
		}
		return ok
	}
	var chosen, files []transport.Info // files: os da origem inteira que ainda passam por latest
	for _, i := range list {
		_, isRefused := refused[i.Path]
		switch {
		case i.Dir && !isRefused:
		case i.Symlink || i.Special:
			if asked(i.Path) || whole {
				s.Skipped = append(s.Skipped, i.Path)
			}
		case repeated[i.Path]:
		default:
			repeated[i.Path] = times[i.Path] > 1
			byPath := asked(i.Path)
			if !i.Dir {
				s.AvailFiles++
				s.AvailBytes = AddBytes(s.AvailBytes, i.Size)
			}
			if byPath || whole && (i.Dir || s.File || p.All || s.Cfg.Latest <= 0) {
				chosen = append(chosen, i)
			}
			if whole && !i.Dir && !s.File && !p.All && s.Cfg.Latest > 0 {
				files = append(files, i)
			}
		}
	}
	slices.Sort(s.Skipped)
	s.Skipped = slices.Compact(s.Skipped)
	for _, a := range p.Ask.Paths {
		if slices.Contains(s.Skipped, a) {
			return fmt.Errorf("%s/%s é um link ou arquivo especial, que o pull não segue: peça o arquivo real", s.Cfg.Name, a)
		}
		if found[a] {
			continue
		}
		for r := range refused {
			if within(a, r) {
				return fmt.Errorf("%s/%s: a pasta %s foi recusada: %s", s.Cfg.Name, a, r, Refuse(r))
			}
		}
		msg := fmt.Sprintf("%s/%s não está na origem", s.Cfg.Name, a)
		for e := range excluded {
			if within(a, e) || within(e, a) {
				return errors.New(msg + "; o exclude do config o tirou")
			}
		}
		return errors.New(msg)
	}

	if slices.ContainsFunc(files, func(i transport.Info) bool { return !i.HasMTime }) {
		return errors.New("o servidor não informa a data dos arquivos, e latest precisa dela: peça o arquivo pelo nome ou use --all")
	}
	// data mais nova; no empate, o maior nome
	slices.SortFunc(files, func(a, b transport.Info) int {
		if c := b.MTime.Compare(a.MTime); c != 0 {
			return c
		}
		return strings.Compare(b.Path, a.Path)
	})
	for n, i := range files {
		switch {
		case asked(i.Path): // já escolhido pelo caminho
		case n < s.Cfg.Latest:
			chosen = append(chosen, i)
		default:
			s.Left++
		}
	}
	slices.SortFunc(chosen, func(a, b transport.Info) int { return strings.Compare(a.Path, b.Path) })
	return s.classify(p, chosen, repeated)
}

// classify vem depois de latest, para o segundo mais novo não entrar calado no lugar de um recusado.
func (s *Source) classify(p Params, chosen []transport.Info, repeated map[string]bool) error {
	project, err := os.OpenRoot(p.Project)
	if err != nil {
		return err
	}
	defer project.Close()
	// A pasta mais funda que já existe no caminho do destino. Um arquivo ali só apareceria no OpenDest, depois do before.
	for d := s.Dir(); ; d = path.Dir(d) {
		// Stat, e não Lstat: um link para pasta dentro do projeto vale; o que sai dele é erro.
		fi, err := project.Stat(filepath.FromSlash(d))
		if d != "." && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)) {
			continue
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("não dá para gravar no destino %s: %s existe e não é uma pasta", s.Cfg.To, d)
		}
		break
	}
	clash := CaseClashes(chosen)
	for _, i := range chosen {
		reason := Refuse(i.Path)
		switch {
		case reason != "":
		case repeated[i.Path]:
			reason = "nome repetido na listagem"
		case clash[i.Path]:
			reason = "outro nome só difere em maiúsculas ou em caracteres invisíveis"
		}
		if reason != "" {
			s.Items = append(s.Items, Item{Remote: i, Action: Refused, Reason: reason})
			continue
		}
		local, err := Look(project, s.Local(i.Path), "")
		if err != nil {
			return err
		}
		it := Classify(i, local, p.Reg.Get(i.Path))
		if p.Force {
			switch {
			case it.Action == Conflict && it.Local.Mode().IsRegular():
				it.Action, it.Force = Download, true
			case it.Action == Verify:
				it.Force = true
			}
		}
		s.Items = append(s.Items, it)
	}
	return nil
}

// Recheck confere now, lida depois de um before, contra o plano mostrado: o que o plano não mostrou,
// ou cujo arquivo local mudou desde então, não está coberto pelo --force. Um verify assim segue comparando,
// e só vira conflito se for diferente. Muda now no lugar.
func Recheck(plan, now []Item) {
	shown := make(map[string]fs.FileInfo, len(plan))
	for _, it := range plan {
		shown[it.Remote.Path] = it.Local
	}
	for n := range now {
		it := &now[n]
		if it.Action != Conflict && !it.Force {
			continue
		}
		was, ok := shown[it.Remote.Path]
		if ok && sameLocal(was, it.Local) {
			continue
		}
		it.Force = false
		if it.Action == Verify {
			continue
		}
		it.Action = Conflict
		it.Reason = "conflito novo depois do before; mova ou apague o arquivo local e rode de novo"
	}
}

func sameLocal(a, b fs.FileInfo) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}
