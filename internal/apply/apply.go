// Package apply executa um plan.Plan num transporte e monta o manifesto novo, que pode ser parcial
// (design §7.2 e §7.5). Run nunca devolve erro: tudo vai em Result e quem chama decide o código de saída.
package apply

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BrendownFerreira/deployer/internal/manifest"
	"github.com/BrendownFerreira/deployer/internal/plan"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// Operações de Failure.Op e de Progress. "skip" é um item que nem foi tentado porque a pasta dele não foi criada.
const (
	opMkdir  = "mkdir"
	opUpload = "upload"
	opChmod  = "chmod"
	opChown  = "chown"
	opDelete = "delete"
	opRmdir  = "rmdir"
	opSkip   = "skip"
	opLink   = "symlink"
)

type Failure struct{ Path, Op, Err string }

type Result struct {
	Uploaded, Deleted, Chmodded []string // Deleted inclui as pastas removidas
	Failed                      []Failure
	Warnings                    []string
}

type Params struct {
	T           transport.Transport
	Root        string            // tg.Path
	Src         string            // origem absoluta
	Files       map[string]string // destino -> origem local absoluta (entradas de "files")
	FilesKey    string            // files ou send_as, a chave do config que as mensagens citam
	Keep        map[string]bool   // destinos com if_exists "keep"; fora de Local quando já existiam no plano
	Plan        plan.Plan
	Local       []manifest.Entry // com Mode já resolvido por perm
	Prev        *manifest.Manifest
	Remote      map[string]transport.Info
	Concurrency int
	ForceDelete bool // apaga mesmo com falha no envio
	OwnerRules  bool // o projeto tem permissions.owner: o chmod não segue link, onde o destino sabe (RootChmoder)
	// Progress é chamado quando cada operação começa. Run serializa as chamadas:
	// quem passa a função não precisa de lock, mas ela não deve bloquear.
	Progress func(op, path string)
	// Sent recebe os bytes lidos de cada arquivo enviado (negativo quando o envio recomeça) e done no fim
	// dele, com o que faltou para o tamanho planejado. Serializado como Progress; nil = não conta.
	Sent func(n int64, done bool)
}

type runner struct {
	Params
	mu          sync.Mutex // protege tudo abaixo e serializa Progress
	res         Result
	rootFailed  bool
	failedDirs  []string
	madeDirs    map[string]bool
	upStat      map[string]transport.Info // upload feito: stat do destino (zero se o Stat falhou)
	modeLost    map[string]bool           // upload feito sem o modo: o chmod do transporte caiu no Write
	gone        map[string]bool           // Delete/RemoveDir concluídos
	kept        map[string]bool           // destinos de Keep que surgiram depois do plano
	chmodWarned bool
	owners      map[string]plan.Chown // o Plan.Chown, por caminho; só lido
	chowned     map[string]bool       // trocas concluídas; sob mu, como o resto
}

// Run executa Mkdir(Root) → Mkdir → Upload (Concurrency workers) → Chown → Chmod → Links → Delete → RemoveDir.
// O arquivo enviado troca de dono dentro do envio, e a pasta que troca de dono recebe o modo antes.
// Hash e Origin do manifesto devolvido ficam para quem chama; Format e Created são preenchidos aqui.
func Run(ctx context.Context, p Params) (Result, *manifest.Manifest) {
	r := &runner{Params: p, madeDirs: map[string]bool{}, upStat: map[string]transport.Info{}, modeLost: map[string]bool{}, gone: map[string]bool{}, kept: map[string]bool{}, owners: map[string]plan.Chown{}, chowned: map[string]bool{}}
	for _, c := range p.Plan.Chown {
		r.owners[c.Path] = c
	}
	r.run(ctx)
	slices.Sort(r.res.Uploaded)
	slices.Sort(r.res.Chmodded)
	return r.res, r.manifest()
}

func (r *runner) fail(path, op string, err error) {
	r.mu.Lock()
	r.res.Failed = append(r.res.Failed, Failure{Path: path, Op: op, Err: err.Error()})
	r.mu.Unlock()
}

func (r *runner) hasFailed(path string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.ContainsFunc(r.res.Failed, func(f Failure) bool { return f.Path == path })
}

func (r *runner) warn(format string, a ...any) {
	r.mu.Lock()
	r.res.Warnings = append(r.res.Warnings, fmt.Sprintf(format, a...))
	r.mu.Unlock()
}

func (r *runner) progress(op, path string) {
	if r.Progress != nil {
		r.mu.Lock()
		r.Progress(op, path)
		r.mu.Unlock()
	}
}

func (r *runner) sent(n int64, done bool) {
	r.mu.Lock()
	r.Sent(n, done)
	r.mu.Unlock()
}

func (r *runner) remote(p string) string { return transport.Join(r.Root, p) }

// blocked diz se p está numa pasta que não foi criada (ou se a raiz falhou).
func (r *runner) blocked(p string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rootFailed {
		return r.Root, true
	}
	for _, d := range r.failedDirs {
		if p == d || strings.HasPrefix(p, d+"/") {
			return d, true
		}
	}
	return "", false
}

// cancelled registra a falha de um item que não chegou a começar por causa do ctx.
func (r *runner) cancelled(ctx context.Context, path, op string) bool {
	if err := ctx.Err(); err != nil {
		r.fail(path, op, err)
		return true
	}
	return false
}

func (r *runner) run(ctx context.Context) {
	if !r.cancelled(ctx, r.Root, opMkdir) {
		r.progress(opMkdir, r.Root)
		if err := r.T.Mkdir(ctx, r.Root); err != nil {
			r.mu.Lock()
			r.rootFailed = true
			r.mu.Unlock()
			r.fail(r.Root, opMkdir, err)
		}
	}
	for _, d := range r.Plan.Mkdir {
		if r.cancelled(ctx, d, opMkdir) {
			continue
		}
		if by, ok := r.blocked(d); ok {
			r.fail(d, opSkip, fmt.Errorf("pasta %q não foi criada", by))
			continue
		}
		r.progress(opMkdir, d)
		if err := r.T.Mkdir(ctx, r.remote(d)); err != nil {
			r.mu.Lock()
			r.failedDirs = append(r.failedDirs, d)
			r.mu.Unlock()
			r.fail(d, opMkdir, err)
			continue
		}
		r.madeDirs[d] = true
	}

	r.upload(ctx)

	for _, c := range r.Plan.Chmod {
		if r.cancelled(ctx, c.Path, opChmod) {
			continue
		}
		if by, ok := r.blocked(c.Path); ok {
			// o mkdir ou o envio deste caminho já foi registrado como falha: não repete.
			if !r.hasFailed(c.Path) {
				r.fail(c.Path, opSkip, fmt.Errorf("pasta %q não foi criada", by))
			}
			continue
		}
		r.chmod(ctx, c)
	}
	r.chowns(ctx) // depois de todo chmod: nada é mexido pelo caminho em algo já entregue

	r.links(ctx) // antes de apagar: a pasta antiga só sai depois de o link apontar para a nova

	postpone, postponed := r.postponer(), 0
	for _, l := range []struct {
		op    string
		paths []string
	}{{opDelete, r.Plan.Delete}, {opRmdir, r.Plan.RemoveDir}} {
		for _, d := range l.paths {
			if postpone(d) {
				postponed++
				continue
			}
			r.remove(ctx, d, l.op)
		}
	}
	if postponed > 0 {
		r.warn("%d exclusões adiadas porque houve falha no envio; o próximo push sem falhas as faz (push --force-delete apaga mesmo assim)", postponed)
	}
}

// chmod aplica um modo do plano.
func (r *runner) chmod(ctx context.Context, c plan.Chmod) {
	r.progress(opChmod, c.Path)
	var err error
	if o, ok := r.T.(transport.RootChmoder); ok && r.OwnerRules {
		err = o.ChmodIn(ctx, r.Root, c.Path, c.Mode)
	} else {
		err = r.T.Chmod(ctx, r.remote(c.Path), c.Mode)
	}
	switch {
	case err == nil:
		r.res.Chmodded = append(r.res.Chmodded, c.Path)
	case errors.Is(err, transport.ErrUnsupported):
		if !r.chmodWarned {
			r.chmodWarned = true
			r.warn("o destino não aplica permissões (chmod): modos não aplicados")
		}
	default:
		r.fail(c.Path, opChmod, err)
	}
}

// chowns troca o dono do que não foi enviado agora: pastas novas e o que já existia. Vai dos filhos para os pais,
// para nenhuma pasta ser entregue antes do que está dentro dela. A troca só apaga setuid e setgid de arquivo, e
// esses são reenviados, então os modos já entraram.
func (r *runner) chowns(ctx context.Context) {
	sent := make(map[string]bool, len(r.Plan.Upload))
	for _, p := range r.Plan.Upload {
		sent[p] = true
	}
	deep := slices.Clone(r.Plan.Chown)
	slices.SortStableFunc(deep, func(a, b plan.Chown) int { return strings.Count(b.Path, "/") - strings.Count(a.Path, "/") })
	for _, c := range deep {
		if sent[c.Path] || r.cancelled(ctx, c.Path, opChown) {
			continue
		}
		if by, ok := r.blocked(c.Path); ok {
			if !r.hasFailed(c.Path) {
				r.fail(c.Path, opSkip, fmt.Errorf("pasta %q não foi criada", by))
			}
			continue
		}
		r.progress(opChown, c.Path)
		err := transport.ErrUnsupported
		if o, ok := r.T.(transport.Owner); ok {
			err = o.Chown(ctx, r.Root, c.Path, c.UID, c.GID)
		}
		r.chownDone(c.Path, err)
	}
}

// chownDone registra a troca de dono de path, ou a recusa dela.
func (r *runner) chownDone(path string, err error) {
	if errors.Is(err, fs.ErrPermission) {
		err = fmt.Errorf("%w; trocar o usuário costuma exigir root, e trocar o grupo exige que o login esteja nele", err)
	}
	if err != nil {
		r.fail(path, opChown, err)
		return
	}
	r.mu.Lock()
	r.chowned[path] = true
	r.mu.Unlock()
}

// pending diz se path tem troca de dono pedida e não feita.
func (r *runner) pending(path string) bool {
	_, want := r.owners[path]
	r.mu.Lock()
	defer r.mu.Unlock()
	return want && !r.chowned[path]
}

// postponer devolve a regra de quais exclusões esperam: com falha no envio, o que ficou no destino
// ainda pode depender dos arquivos antigos. A exceção é a troca de arquivo por pasta (ou o inverso),
// em que o envio falhou justamente porque o item antigo ocupa o lugar.
func (r *runner) postponer() func(string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	failed, above := map[string]bool{}, map[string]bool{} // above: as pastas acima do que falhou
	for _, f := range r.res.Failed {
		if f.Op != opMkdir && f.Op != opUpload && f.Op != opSkip && f.Op != opLink {
			continue
		}
		failed[f.Path] = true
		for d := path.Dir(f.Path); d != "." && d != "/" && !above[d]; d = path.Dir(d) {
			above[d] = true
		}
	}
	return func(p string) bool {
		if r.ForceDelete || len(failed) == 0 || above[p] {
			return false
		}
		for d := p; d != "." && d != "/"; d = path.Dir(d) {
			if failed[d] {
				return false
			}
		}
		return true
	}
}

// links só troca um link com todo o envio feito: ele costuma pôr no ar a pasta que acabou de subir.
func (r *runner) links(ctx context.Context) {
	// como as exclusões, os links não esperam por uma troca de dono recusada: o que eles servem já subiu
	failed := slices.ContainsFunc(r.res.Failed, func(f Failure) bool { return f.Op != opChown })
	for _, l := range r.linkOrder() {
		if r.cancelled(ctx, l.Path, opLink) {
			continue
		}
		if failed {
			r.fail(l.Path, opSkip, errors.New("link não criado, porque houve falha no envio"))
			continue
		}
		r.progress(opLink, l.Path)
		if err := r.link(ctx, l); err != nil {
			r.fail(l.Path, opLink, err)
		}
	}
}

// linkOrder põe antes o link por onde passa o alvo de outro: no Windows, o link criado antes do alvo não abre a pasta.
func (r *runner) linkOrder() (out []plan.Link) {
	left := slices.DeleteFunc(slices.Clone(r.Plan.Links), func(l plan.Link) bool { return !l.Todo() })
	for len(left) > 0 {
		next := max(0, slices.IndexFunc(left, func(l plan.Link) bool { // -1: um aponta para o outro, e a ordem não importa
			to := l.To
			if !transport.IsAbs(to) {
				to = transport.Join(path.Dir(r.remote(l.Path)), to)
			}
			to = filepath.ToSlash(to) // num destino local no Windows a raiz vem com "\" e o alvo absoluto, com "/"
			return !slices.ContainsFunc(left, func(o plan.Link) bool { return strings.HasPrefix(to+"/", filepath.ToSlash(r.remote(o.Path))+"/") })
		}))
		out = append(out, left[next])
		left = slices.Delete(left, next, next+1)
	}
	return out
}

func (r *runner) link(ctx context.Context, l plan.Link) error {
	lk, ok := r.T.(transport.Linker)
	if !ok {
		return transport.ErrUnsupported
	}
	p, aside := r.remote(l.Path), r.remote(l.Aside)
	uctx := context.WithoutCancel(ctx) // também com Ctrl-C: o caminho não pode ficar sem o que tinha
	worked := l.Aside != ""            // o que há no lugar serve, e não pode dar a vez a um link que não abre
	if worked {
		if err := lk.Rename(ctx, p, aside); err != nil {
			return err
		}
	} else if l.Action == plan.LinkUpdate {
		_, err := r.T.Follow(ctx, p)
		worked = err == nil
	}
	restore := func(err error) error {
		if l.Aside == "" {
			return err
		}
		if rerr := lk.Rename(uctx, aside, p); rerr != nil {
			return fmt.Errorf("%w; o que estava no lugar ficou em %s: %v", err, l.Aside, rerr)
		}
		return err
	}
	if err := lk.Link(ctx, l.To, p); err != nil {
		return restore(err)
	}
	if _, err := r.T.Follow(ctx, p); err != nil {
		if !worked {
			r.warn("o link %s aponta para %s, que não existe no destino", l.Path, l.To)
			return nil
		}
		err = fmt.Errorf("%s não existe no destino, ou não abre; ficou o que estava no lugar: %w", l.To, err)
		if l.Aside == "" {
			if uerr := lk.Link(uctx, l.Cur, p); uerr != nil {
				return fmt.Errorf("%w; o link não voltou a apontar para %s: %v", err, l.Cur, uerr)
			}
			return err
		}
		if uerr := r.T.Remove(uctx, p); uerr != nil {
			return fmt.Errorf("%w; o que estava no lugar ficou em %s: %v", err, l.Aside, uerr)
		}
		return restore(err)
	}
	if l.Action != plan.LinkReplace {
		return nil
	}
	for _, i := range append(slices.Clone(l.Items), "") { // só o que o plano mostrou; o que surgiu depois segura a pasta
		if err := r.T.Remove(ctx, transport.Join(aside, i)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("o link foi criado, mas não deu para apagar tudo o que estava no lugar; o resto ficou em %s: %w", l.Aside, err)
		}
		gone := transport.Join(l.Path, i)
		r.gone[gone] = true
		r.res.Deleted = append(r.res.Deleted, gone)
	}
	return nil
}

// remove apaga um item. Se a raiz não existe, nada é apagado; falha de RemoveDir é aviso, não falha.
func (r *runner) remove(ctx context.Context, path, op string) {
	if r.cancelled(ctx, path, op) {
		return
	}
	if by, ok := r.blocked(path); ok && by == r.Root {
		r.fail(path, opSkip, errors.New("raiz do destino não foi criada"))
		return
	}
	r.progress(op, path)
	if err := r.T.Remove(ctx, r.remote(path)); err != nil {
		if op == opRmdir {
			r.warn("pasta %s não removida: %v", path, err)
		} else {
			r.fail(path, op, err)
		}
		return
	}
	r.gone[path] = true
	r.res.Deleted = append(r.res.Deleted, path)
}

func (r *runner) upload(ctx context.Context) {
	idx := make(map[string]manifest.Entry, len(r.Local))
	for _, e := range r.Local {
		idx[e.Path] = e
	}
	jobs := make(chan string)
	var wg sync.WaitGroup
	for range min(max(r.Concurrency, 1), max(len(r.Plan.Upload), 1)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range jobs {
				r.uploadOne(ctx, p, idx[p])
			}
		}()
	}
	for _, p := range r.Plan.Upload {
		jobs <- p
	}
	close(jobs)
	wg.Wait()
}

func (r *runner) uploadOne(ctx context.Context, p string, e manifest.Entry) {
	if r.cancelled(ctx, p, opUpload) {
		return
	}
	if by, ok := r.blocked(p); ok {
		r.fail(p, opSkip, fmt.Errorf("pasta %q não foi criada", by))
		return
	}
	var mode uint32 // 0 = padrão do servidor, também quando o destino não aplica modos
	if r.T.Caps().Chmod && e.Mode != "" {
		m, err := manifest.ParseMode(e.Mode)
		if err != nil {
			r.fail(p, opUpload, err)
			return
		}
		mode = m
	}
	if r.Keep[p] { // entre o plano e o envio houve uma pergunta e talvez um hook
		switch _, err := r.T.Stat(ctx, r.remote(p)); {
		case err == nil:
			r.mu.Lock()
			r.kept[p] = true
			r.mu.Unlock()
			r.warn("%s passou a existir no destino depois do plano: não foi enviado (if_exists é keep)", p)
			return
		case !errors.Is(err, fs.ErrNotExist):
			r.fail(p, opUpload, err)
			return
		}
	}
	r.progress(opUpload, p)
	srcPath := filepath.Join(r.Src, filepath.FromSlash(p))
	fromFiles := false
	if s, ok := r.Files[p]; ok {
		srcPath, fromFiles = s, true
	}
	f, err := os.Open(srcPath)
	if err != nil {
		if pe, ok := errors.AsType[*fs.PathError](err); fromFiles && ok { // o caminho local não pode sair
			err = fmt.Errorf("arquivo de %s para %q: %w", r.FilesKey, p, pe.Err)
		}
		r.fail(p, opUpload, err)
		return
	}
	defer f.Close()
	var rd io.ReadSeeker = f
	if fromFiles {
		rd = pathHider{f}
	}
	if r.Sent != nil {
		m := &meter{ReadSeeker: rd, add: r.sent}
		rd = m
		defer func() { r.sent(e.Size-m.pos, true) }()
	}
	c, owned := r.owners[p]
	var refused error
	if o, ok := r.T.(transport.Owner); ok && owned { // dono e modo no arquivo aberto, antes de ele ter o nome
		refused, err = o.WriteAs(ctx, r.Root, p, rd, mode, c.UID, c.GID)
	} else {
		err = r.T.Write(ctx, r.remote(p), rd, mode)
	}
	if err != nil {
		r.fail(p, opUpload, err)
		return
	}
	if owned {
		r.chownDone(p, refused)
	}
	withheld := refused != nil && mode&0o6000 != 0 // o transporte não deu os bits ao dono errado
	info, err := r.T.Stat(ctx, r.remote(p))
	if err != nil {
		r.warn("stat de %s após o envio falhou: %v", p, err)
	}
	r.mu.Lock()
	r.upStat[p] = info
	// Sem chmod agora (o FTP desliga o SITE CHMOD no meio de um Write e segue sem ele, inclusive
	// para os envios seguintes), o modo pedido não foi aplicado e o manifesto não pode afirmá-lo.
	r.modeLost[p] = withheld || e.Mode != "" && !r.T.Caps().Chmod
	r.res.Uploaded = append(r.res.Uploaded, p)
	r.mu.Unlock()
}

// Manifest é o manifesto de um plano vazio: o que Run devolveria sem tocar no destino.
func Manifest(p Params) *manifest.Manifest { return (&runner{Params: p}).manifest() }

// manifest monta o manifesto só com o que sabemos estar no destino (design §7.5, falha parcial).
func (r *runner) manifest() *manifest.Manifest {
	prev := map[string]*manifest.Entry{}
	if r.Prev != nil {
		prev = r.Prev.Index()
	}
	var out []manifest.Entry
	seen := make(map[string]bool, len(r.Local))
	tried := map[string]bool{} // itens que o plano mandou enviar ou criar
	for _, l := range [][]string{r.Plan.Upload, r.Plan.Mkdir} {
		for _, p := range l {
			tried[p] = true
		}
	}
	// Chmod planejado que não foi aplicado: o manifesto não pode afirmar o modo novo.
	chmodPending := map[string]bool{}
	done := map[string]bool{}
	for _, p := range r.res.Chmodded {
		done[p] = true
	}
	for _, c := range r.Plan.Chmod {
		chmodPending[c.Path] = !done[c.Path]
	}
	local := make(map[string]bool, len(r.Local))
	for _, e := range r.Local {
		local[e.Path] = true
	}
	for p := range r.Keep { // o que já existia no destino entra como "files", para nunca ser apagado
		if local[p] && !r.kept[p] {
			continue
		}
		e := manifest.Entry{Path: p, Kind: manifest.File} // sem hash: não foi o deployer que enviou
		if pe := prev[p]; pe != nil {
			e = *pe
		}
		e.Files = true
		out = append(out, e)
		seen[p] = true
	}
	for _, e := range r.Local {
		if seen[e.Path] {
			continue
		}
		seen[e.Path] = true
		if r.gone[e.Path] { // o item foi apagado nesta execução: não há nada no destino
			continue
		}
		pe, inPrev := prev[e.Path]
		var ne manifest.Entry
		switch st, up := r.upStat[e.Path]; {
		case up: // enviado: stat novo (zero se o Stat falhou; o próximo plano reenvia e marca divergência)
			ne = e
			ne.RSize, ne.RMTime = st.Size, mtime(st)
		case e.Kind == manifest.Dir && r.madeDirs[e.Path]:
			ne = e
		case tried[e.Path]:
			// envio ou Mkdir que falhou (ou foi pulado): só vale o que o Prev já sabia.
			if !inPrev {
				continue
			}
			ne = *pe
		case inPrev: // não enviado: os dados do destino são os do Prev
			ne = e
			ne.RSize, ne.RMTime = pe.RSize, pe.RMTime
		default: // sem Prev: vale o que o destino já tinha, se for do mesmo tipo
			rm, ok := r.Remote[e.Path]
			if !ok || rm.Symlink || rm.Dir != (e.Kind == manifest.Dir) {
				continue
			}
			ne = e
			if e.Kind == manifest.File {
				ne.RSize, ne.RMTime = rm.Size, mtime(rm)
			}
		}
		if (chmodPending[e.Path] || r.modeLost[e.Path]) && ne.Kind == e.Kind {
			// Vale o modo do Prev; sem ele, "" não é parseável e o plano agenda o chmod de novo
			// (sem HasMode no destino, o manifesto é a única memória do modo aplicado).
			// Arquivo enviado sem o modo é outro arquivo: não herda o do que ele substituiu.
			ne.Mode = ""
			if inPrev && pe.Kind == e.Kind && !r.modeLost[e.Path] {
				ne.Mode = pe.Mode
			}
		}
		if inPrev && pe.Files && pe.Kind == manifest.Dir && ne.Kind == manifest.Dir { // pasta que já foi de folders
			ne.Files = true
		}
		out = append(out, ne)
	}
	// Entradas do Prev que saíram da origem: ficam se o item continua no destino (apagar falhou
	// ou não rodou, ou é pasta que o plano não removeu por ter conteúdo que sobrevive).
	planned := map[string]bool{}
	for _, l := range [][]string{r.Plan.Delete, r.Plan.RemoveDir} {
		for _, p := range l {
			planned[p] = true
		}
	}
	if r.Prev != nil {
		for _, pe := range r.Prev.Entries {
			if seen[pe.Path] || r.gone[pe.Path] {
				continue
			}
			if pe.Files { // "files" é mantido sempre: o deployer não o apaga
				out = append(out, pe)
				continue
			}
			if rm, ok := r.Remote[pe.Path]; planned[pe.Path] || (pe.Kind == manifest.Dir && ok && rm.Dir) {
				out = append(out, pe)
			}
		}
	}
	for i := range out { // troca pedida e não feita fica no histórico, para o próximo push tentar de novo
		out[i].Chown = r.pending(out[i].Path)
	}
	slices.SortFunc(out, func(a, b manifest.Entry) int { return strings.Compare(a.Path, b.Path) })
	return &manifest.Manifest{Format: 1, Created: time.Now().UTC(), Entries: out}
}

func mtime(i transport.Info) time.Time {
	if i.HasMTime {
		return i.MTime
	}
	return time.Time{}
}

// meter conta o que é lido e continua io.Seeker: é por ele que o SFTP reenvia depois de uma queda.
type meter struct {
	io.ReadSeeker
	pos int64
	add func(n int64, done bool)
}

func (m *meter) Read(b []byte) (int, error) {
	n, err := m.ReadSeeker.Read(b)
	m.pos += int64(n)
	m.add(int64(n), false)
	return n, err
}

func (m *meter) Seek(off int64, whence int) (int64, error) {
	pos, err := m.ReadSeeker.Seek(off, whence)
	if err == nil && pos != m.pos {
		m.add(pos-m.pos, false)
		m.pos = pos
	}
	return pos, err
}

// pathHider troca o *fs.PathError de Read pela causa: o erro sobe por Write e o caminho local não pode sair.
type pathHider struct{ io.ReadSeeker }

func (h pathHider) Read(b []byte) (int, error) {
	n, err := h.ReadSeeker.Read(b)
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		err = pe.Err
	}
	return n, err
}
