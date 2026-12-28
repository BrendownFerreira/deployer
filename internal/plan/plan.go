// Package plan decide o que um deploy envia, apaga, altera ou apenas reporta.
// É uma função pura sobre a varredura local, o manifesto anterior e a listagem remota (design §7.3 e §7.4).
package plan

import (
	"slices"
	"sort"
	"strings"

	"github.com/BrendownFerreira/deployer/internal/manifest"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

type Input struct {
	Local  []manifest.Entry
	Prev   *manifest.Manifest        // nil = primeiro deploy
	Remote map[string]transport.Info // listagem já podada pelo exclude
	Caps   transport.Caps
	Mirror bool
	Keep   []string         // fora da listagem, mas o destino pode tê-los com outras maiúsculas: nem eles nem o que está dentro são tocados
	Owners map[string]Chown // o dono pedido, por caminho de Local
}

type Chmod struct {
	Path string
	Mode uint32
	Dir  bool
}

// Chown é um item cujo dono o push troca. Owner é o texto do config; UID e GID -1 ficam como estão.
type Chown struct {
	Path, Owner string
	UID, GID    int
}

func (c Chown) differs(r transport.Info) bool {
	return !r.HasOwner || c.UID >= 0 && c.UID != r.UID || c.GID >= 0 && c.GID != r.GID
}

// Ações de um Link.
const (
	LinkCreate  = "create"
	LinkUpdate  = "update"  // é um link para outro lugar
	LinkSame    = "same"    // já está certo
	LinkKeep    = "keep"    // há outra coisa no lugar, e ela fica
	LinkBackup  = "backup"  // o que há no lugar vira Aside
	LinkReplace = "replace" // o que há no lugar é apagado
)

// Link é um link de symlinks. Quem o monta é quem consulta o destino, e não Build.
type Link struct {
	Path, To, Action string
	Cur              string   // para onde o link atual aponta, em LinkUpdate
	Aside            string   // em backup e replace: o nome livre para onde vai o que está no lugar
	Dir              bool     // o que está no lugar é uma pasta
	Items            []string // em replace: o que há dentro dela, do mais fundo para o mais raso
}

// Todo diz se o link muda algo no destino.
func (l Link) Todo() bool { return l.Action != LinkSame && l.Action != LinkKeep }

type Plan struct {
	FirstDeploy          bool
	Mkdir                []string // da mais rasa para a mais funda
	Upload               []string
	Chmod                []Chmod
	Chown                []Chown  // o que será enviado ou criado, e o que já existe com outro dono
	Delete               []string // arquivos e symlinks
	RemoveDir            []string // da mais funda para a mais rasa
	Drift                []string
	Foreign              []string
	UntrackedOverwritten []string
	Links                []Link
}

// Empty diz se não há nada a executar (Foreign e FirstDeploy são só informativos).
func (p Plan) Empty() bool {
	return len(p.Mkdir)+len(p.Upload)+len(p.Chmod)+len(p.Chown)+len(p.Delete)+len(p.RemoveDir) == 0 && !slices.ContainsFunc(p.Links, Link.Todo)
}

func depth(p string) int { return strings.Count(p, "/") }

// ancestors chama f para cada pasta acima de p.
func ancestors(p string, f func(string)) {
	for i := strings.LastIndexByte(p, '/'); i > 0; i = strings.LastIndexByte(p[:i], '/') {
		f(p[:i])
	}
}

func Build(in Input) Plan {
	p := Plan{FirstDeploy: in.Prev == nil}
	var prevIdx map[string]*manifest.Entry
	if in.Prev != nil {
		prevIdx = in.Prev.Index()
	}
	prev := func(path string) (manifest.Entry, bool) {
		pe, ok := prevIdx[path]
		if !ok {
			return manifest.Entry{}, false
		}
		return *pe, true
	}
	local := make(map[string]struct{}, len(in.Local))
	var dirCands []string // pastas a remover, antes de checar se ficam vazias

	// drop trata um item do destino que não deve continuar lá: só o que o deployer
	// enviou (owned) ou o que o --mirror manda apagar sai; o resto é só reportado.
	drop := func(r transport.Info, owned bool) {
		switch {
		case !owned && !in.Mirror:
			p.Foreign = append(p.Foreign, r.Path)
		case r.Dir:
			dirCands = append(dirCands, r.Path)
		default:
			p.Delete = append(p.Delete, r.Path)
		}
	}
	// owned: o manifesto anterior tem o caminho com o mesmo tipo do destino. Symlink nunca é "nosso".
	owned := func(r transport.Info) bool {
		pe, ok := prev(r.Path)
		return ok && !r.Symlink && (pe.Kind == manifest.Dir) == r.Dir
	}

	// Symlink no destino onde a origem tem pasta: nada é escrito nela nem abaixo (cairia fora da raiz).
	// O symlink é divergência e estrangeiro; só o --mirror o apaga, e a pasta nasce no push seguinte.
	var blocked []string
	for _, e := range in.Local {
		if r, ok := in.Remote[e.Path]; ok && e.Kind == manifest.Dir && r.Symlink {
			blocked = append(blocked, e.Path)
			p.Drift = append(p.Drift, e.Path)
			p.Foreign = append(p.Foreign, e.Path)
			if in.Mirror {
				p.Delete = append(p.Delete, e.Path)
			}
		}
	}
	underLink := func(path string) bool {
		for _, b := range blocked {
			if path == b || strings.HasPrefix(path, b+"/") {
				return true
			}
		}
		return false
	}

	for _, e := range in.Local {
		local[e.Path] = struct{}{}
		if underLink(e.Path) {
			continue
		}
		r, inRemote := in.Remote[e.Path]
		pe, inPrev := prev(e.Path)
		if e.Kind == manifest.Dir {
			sameKind := inRemote && r.Dir
			if !inRemote || !sameKind {
				p.Mkdir = append(p.Mkdir, e.Path)
			}
			if inRemote && !sameKind {
				if inPrev && pe.Files { // "files" nunca é apagado, nem quando a origem ganha uma pasta com o nome
					p.Foreign = append(p.Foreign, e.Path)
				} else {
					drop(r, owned(r))
				}
			}
			if !inRemote || sameKind { // sobre arquivo estrangeiro não há o que chmodar
				planChmod(&p, in.Caps, e, r, sameKind, pe, inPrev && pe.Kind == manifest.Dir)
			}
			continue
		}
		inPrev = inPrev && pe.Kind == manifest.File && pe.Hash != "" // sem hash: já estava lá, o deployer não o enviou
		switch {
		case inRemote && r.Symlink: // nunca chmod: seguiria o link
			p.Upload = append(p.Upload, e.Path)
			p.Drift = append(p.Drift, e.Path)
		case inRemote && r.Dir:
			p.Upload = append(p.Upload, e.Path) // vai falhar alto no envio; nada é apagado sem mirror
			drop(r, owned(r))
		case !inPrev:
			p.Upload = append(p.Upload, e.Path)
			if inRemote {
				p.UntrackedOverwritten = append(p.UntrackedOverwritten, e.Path)
			}
		case !inRemote || !statMatches(in.Caps, r, pe): // mesmo que a origem também tenha mudado
			p.Upload = append(p.Upload, e.Path)
			p.Drift = append(p.Drift, e.Path)
		case pe.Hash != e.Hash:
			p.Upload = append(p.Upload, e.Path)
		default: // não vai ser enviado: só o modo pode ter mudado
			planChmod(&p, in.Caps, e, r, true, pe, true)
		}
	}

	// O que é enviado ou criado nasce do login: a troca vale mesmo que o destino já tivesse o dono certo.
	born := map[string]bool{}
	for _, l := range [][]string{p.Upload, p.Mkdir} {
		for _, path := range l {
			born[path] = true
		}
	}
	for _, e := range in.Local {
		c, ok := in.Owners[e.Path]
		if !ok || underLink(e.Path) {
			continue
		}
		r, found := in.Remote[e.Path]
		if !born[e.Path] {
			if !found {
				continue
			}
			// Setuid e setgid de arquivo não se repõem pelo caminho (a troca os apaga, e o chmod seguiria um link
			// posto no meio): com o dono ou o modo a mudar, o arquivo é reenviado e recebe os dois antes do nome.
			same := func(x Chmod) bool { return x.Path == e.Path }
			m, err := manifest.ParseMode(e.Mode)
			setid := err == nil && in.Caps.Chmod && e.Kind == manifest.File && m&0o6000 != 0
			if !c.differs(r) && !(setid && slices.ContainsFunc(p.Chmod, same)) {
				continue
			}
			if setid {
				p.Upload = append(p.Upload, e.Path)
				p.Chmod = slices.DeleteFunc(p.Chmod, same)
			}
		}
		p.Chown = append(p.Chown, c)
	}
	slices.SortFunc(p.Chown, func(a, b Chown) int { return strings.Compare(a.Path, b.Path) })

	// Um item do destino que só difere de um local nas maiúsculas fica: num destino que ignora
	// maiúsculas é o mesmo arquivo, e o Delete (que roda depois do Upload) levaria o recém-enviado.
	folded := make(map[string]struct{}, len(local))
	for path := range local {
		folded[strings.ToLower(path)] = struct{}{}
	}
	kept := make(map[string]struct{}, len(in.Keep))
	for _, path := range in.Keep {
		kept[strings.ToLower(path)] = struct{}{}
	}
	underKept := func(path string) bool {
		low := strings.ToLower(path)
		_, found := kept[low]
		ancestors(low, func(d string) {
			if _, ok := kept[d]; ok {
				found = true
			}
		})
		return found
	}
	for path, r := range in.Remote {
		if _, ok := local[path]; ok || underKept(path) {
			continue
		}
		if pe, ok := prev(path); ok && pe.Files { // "files" nunca é apagado, nem com --mirror
			p.Foreign = append(p.Foreign, path)
			continue
		}
		if _, ok := folded[strings.ToLower(path)]; !ok {
			drop(r, owned(r))
		}
	}

	// Uma pasta só sai se ficar vazia: conteúdo que sobrevive (estrangeiro sem mirror) a segura.
	cand := make(map[string]struct{}, len(dirCands))
	for _, d := range dirCands {
		cand[d] = struct{}{}
	}
	gone := make(map[string]struct{}, len(p.Delete))
	for _, d := range p.Delete {
		gone[d] = struct{}{}
	}
	nonEmpty := map[string]struct{}{}
	mark := func(d string) { nonEmpty[d] = struct{}{} }
	if in.Prev != nil {
		for _, pe := range in.Prev.Entries { // o que nunca é apagado pode estar no exclude, fora da listagem, e segura a pasta dele
			if pe.Files {
				ancestors(pe.Path, mark)
			}
		}
	}
	for path := range in.Remote {
		_, c := cand[path]
		_, g := gone[path]
		if !c && !g {
			ancestors(path, mark)
		}
	}
	SortDeep(dirCands, true)
	for _, d := range dirCands {
		if _, keep := nonEmpty[d]; keep {
			continue
		}
		p.RemoveDir = append(p.RemoveDir, d)
	}

	SortDeep(p.Mkdir, false)
	sort.Slice(p.Chmod, func(i, j int) bool { return p.Chmod[i].Path < p.Chmod[j].Path })
	for _, l := range [][]string{p.Upload, p.Delete, p.Drift, p.Foreign, p.UntrackedOverwritten} {
		slices.Sort(l)
	}
	return p
}

// SortDeep ordena por profundidade (desc = mais funda primeiro) e, em empate, por nome.
func SortDeep(l []string, desc bool) {
	sort.Slice(l, func(i, j int) bool {
		di, dj := depth(l[i]), depth(l[j])
		if di != dj {
			return (di < dj) != desc
		}
		return l[i] < l[j]
	})
}

// statMatches compara o destino com o que ele reportou logo após o envio anterior.
func statMatches(c transport.Caps, r transport.Info, pe manifest.Entry) bool {
	if r.Size != pe.RSize {
		return false
	}
	if c.MTime && r.HasMTime && !pe.RMTime.IsZero() {
		return r.MTime.Equal(pe.RMTime)
	}
	return true
}

// planChmod só cuida de itens que não serão enviados (o modo do arquivo enviado vai no Write).
// Vale para pastas (Mkdir cria sem modo) e arquivos inalterados. sameKind diz que r é o mesmo tipo da entrada local.
func planChmod(p *Plan, c transport.Caps, e manifest.Entry, r transport.Info, sameKind bool, pe manifest.Entry, inPrev bool) {
	if !c.Chmod {
		return
	}
	want, err := manifest.ParseMode(e.Mode)
	if err != nil { // o scanner só emite modos válidos; sem modo desejado não há o que aplicar
		return
	}
	prevMode, perr := manifest.ParseMode(pe.Mode)
	prevDiffers := !inPrev || perr != nil || prevMode != want
	chmod := Chmod{Path: e.Path, Mode: want, Dir: e.Kind == manifest.Dir}
	switch {
	case sameKind && r.HasMode && r.Mode != want:
		p.Chmod = append(p.Chmod, chmod)
		// remoto ainda no modo antigo depois de a regra mudar não é divergência
		if !(inPrev && perr == nil && prevDiffers && r.Mode == prevMode) {
			p.Drift = append(p.Drift, e.Path)
		}
	case sameKind && r.HasMode: // já está no modo desejado
	case prevDiffers:
		p.Chmod = append(p.Chmod, chmod)
	}
}
