package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/match"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/internal/pull"
	"github.com/BrendownFerreira/deployer/internal/state"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// busyError: push em andamento e uma origem que roda comando no servidor (código 3, com a própria mensagem).
type busyError struct{ msg string }

func (e busyError) Error() string { return e.msg }

// leakError tem uma linha por item: finish passa esc em cada uma, porque as quebras são daqui.
type leakError struct{ lines []string }

func (e leakError) Error() string { return strings.Join(e.lines, "\n") }
func (e leakError) Unwrap() error { return config.ErrConfig }

func (a *app) pull(ctx context.Context, o opts, rep *report) (err error) {
	cfg, err := config.Load(o.config)
	if err != nil {
		return err
	}
	if err := a.gate(ctx, o, cfg); err != nil {
		return err
	}
	names, asks := pull.ParseAsks(o.sources)
	tg, list, err := cfg.PullTarget(o.target, names)
	if err != nil {
		return err
	}
	if o.force && len(names) == 0 {
		return fmt.Errorf("%w: --force exige ao menos uma origem escrita na linha", config.ErrConfig)
	}
	var secrets []string
	for _, src := range list {
		if len(asks[src.Name].Paths) > 0 && !src.Hooks.Empty() {
			return fmt.Errorf("%w: alvo %q: origem %q tem hooks: peça a origem inteira", config.ErrConfig, tg.Name, src.Name)
		}
		secrets = append(secrets, src.HookSecrets...)
	}
	a.addSecrets(tg, secrets)
	for _, src := range list {
		if err := pull.CheckDest(cfg, o.config, tg, src); err != nil {
			return err
		}
		if _, err := match.NewBare(src.Exclude); err != nil {
			return fmt.Errorf("%w: alvo %q: origem %q: %v", config.ErrConfig, tg.Name, src.Name, err)
		}
	}
	var targets []pull.PushExclude
	for _, n := range slices.Sorted(maps.Keys(cfg.Targets)) {
		x := pull.PushExclude{Target: n, Err: cfg.Targets[n].ExcludeErr()}
		if x.Err == nil { // com a variável ausente o padrão ficou vazio, e o match falharia sem citá-la
			pats := pushExcludes(cfg, cfg.Targets[n], o.config)
			if x.M, err = match.New(pats); err != nil {
				return inTarget(n, patternErr(cfg, cfg.Targets[n], pats, err))
			}
		}
		targets = append(targets, x)
	}
	stateDir, err := paths.StateDir()
	if err != nil {
		return err
	}

	defer func() {
		if err != nil && ctx.Err() != nil { // o resto dos erros é só consequência do cancelamento
			err = errors.New("cancelado")
		}
	}()
	t, err := a.env.Connect(ctx, tg, o.acceptNewHost)
	if err != nil {
		return err
	}
	defer t.Close()
	warn := func(msgs ...string) { a.warn(rep, o.json, msgs...) }
	defer func() {
		if w, ok := t.(interface{ Warnings() []string }); ok {
			warn(w.Warnings()...)
		}
	}()
	if err := a.checkLock(ctx, o, tg, list, t, warn); err != nil {
		return err
	}
	if !t.Caps().MTime {
		warn(noMTimeMsg)
	}

	var srcs []*pull.Source
	for _, src := range list {
		dest := filepath.Join(cfg.Dir, filepath.FromSlash(src.To))
		s := pull.Read(ctx, pull.Params{T: t, Root: tg.Path, Project: cfg.Dir, Ask: asks[src.Name], All: o.all, Force: o.force,
			Reg: pull.OpenRegistry(stateDir, pull.KeyOf(o.config, tg, dest, src))}, src)
		if s.State == pull.StateError {
			if ctx.Err() != nil || errors.Is(s.Err, transport.ErrLost) {
				return fmt.Errorf("origem %q: %w", src.Name, s.Err)
			}
			s.Err = errors.New(a.scrub(sourceMsg(s)))
		}
		warn(sourceWarnings(tg, s)...)
		srcs = append(srcs, s)
	}
	rep.Plan = toJSONPull(srcs)
	if !o.json {
		a.printPull(srcs, o.verbose)
	}
	failed := false
	if o.dryRun {
		for _, s := range srcs {
			if s.State == pull.StateError {
				failed = true
				fmt.Fprintf(a.err, "falha (source) %s: %s\n", esc(s.Cfg.Name), esc(s.Err.Error()))
			}
		}
	}
	if err := checkLeaks(ctx, cfg, srcs, targets, o.verbose); err != nil {
		return err
	}
	for _, s := range srcs {
		rels := locals(s)
		if len(rels) == 0 {
			continue
		}
		left, err := pull.NotIgnored(ctx, cfg.Dir, rels)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			warn("não deu para conferir o .gitignore: " + err.Error())
		} else if len(left) > 0 {
			line := match.Literal(s.Cfg.To)
			if !s.File {
				line += "/"
			}
			warn(fmt.Sprintf("origem %s: o git não ignora o que vem do servidor; acrescente ao .gitignore: %s", s.Cfg.Name, line))
		}
	}
	if !o.dryRun {
		return errors.New("pull: use --dry-run")
	}
	if failed {
		return errFailed
	}
	return nil
}

// checkLock só consulta a trava do push. Ocupada, ela barra as origens que rodam comando no servidor.
func (a *app) checkLock(ctx context.Context, o opts, tg *config.Target, list []*config.PullSource, t transport.Transport, warn func(...string)) error {
	loc, err := state.Locate(ctx, tg, t) // loc.Warning fica de fora: o pull não guarda estado de deploy
	if err != nil {
		return err
	}
	li, err := state.Peek(ctx, loc)
	if err != nil || li == nil {
		return err
	}
	msg := lockedMsg(*li)
	if a.env.Now().Sub(li.Time) > staleLock {
		warn(fmt.Sprintf("lock abandonado (%s)", msg))
		return nil
	}
	var remote []string
	for _, src := range list {
		if len(src.Hooks.Remote.Before)+len(src.Hooks.Remote.After) > 0 {
			remote = append(remote, src.Name)
		}
	}
	if len(remote) > 0 && !o.dryRun {
		return busyError{fmt.Sprintf("%s; com comando no servidor: %s; espere o push terminar ou peça as outras pelo nome", msg, strings.Join(remote, ", "))}
	}
	warn(msg)
	return nil
}

// sourceMsg é o motivo de uma origem em erro.
func sourceMsg(s *pull.Source) string {
	if strings.Contains(s.Err.Error(), "path escapes from parent") { // o os.Root não exporta este erro
		return fmt.Sprintf("o destino %s passa por um link que o pull não segue; aponte to para a pasta real", s.Cfg.To)
	}
	return s.Err.Error()
}

func sourceWarnings(tg *config.Target, s *pull.Source) (out []string) {
	if s.State != pull.StateOK {
		return nil
	}
	name := s.Cfg.Name
	if s.AvailFiles+len(s.Items)+len(s.Skipped) == 0 {
		msg := fmt.Sprintf("origem %s vazia", name)
		if tg.Type == "ftp" { // muitos servidores listam vazio em vez de negar
			msg += " ou sem permissão"
		}
		out = append(out, msg)
	}
	for _, p := range s.Skipped {
		out = append(out, fmt.Sprintf("link ou arquivo especial pulado: %s/%s", name, p))
	}
	if s.Left > 0 && len(s.Cfg.Hooks.Remote.After) > 0 {
		msg := fmt.Sprintf("%d arquivos não serão baixados, e hooks.remote.after pode apagá-los", s.Left)
		if s.Left == 1 {
			msg = "1 arquivo não será baixado, e hooks.remote.after pode apagá-lo"
		}
		out = append(out, fmt.Sprintf("origem %s: %s", name, msg))
	}
	return out
}

// locals são os caminhos daqui, relativos ao projeto, do que foi pedido e não foi recusado.
func locals(s *pull.Source) (out []string) {
	if s.State != pull.StateOK {
		return nil
	}
	for _, it := range s.Items {
		if it.Action != pull.Refused {
			out = append(out, s.Local(it.Remote.Path))
		}
	}
	return out
}

// checkLeaks barra o que o próximo push enviaria de volta, com as linhas de exclude que faltam.
func checkLeaks(ctx context.Context, cfg *config.Config, srcs []*pull.Source, targets []pull.PushExclude, verbose bool) error {
	var out []string
	add := func(l []string, s string) []string {
		if slices.Contains(l, s) {
			return l
		}
		return append(l, s)
	}
	missing := map[string][]string{} // por alvo
	for _, s := range srcs {         // uma chamada por origem: o erro do to igual ao source não diz de qual é
		rels := locals(s)
		if s.State == pull.StateHook {
			rels = []string{s.Cfg.To + "/"}
		}
		leaks := pull.Leaks(cfg.Source, cfg.Dir, rels, targets)
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, l := range leaks {
			switch {
			case l.Err != nil && l.Target == "":
				out = add(out, fmt.Sprintf("origem %q: %v", s.Cfg.Name, l.Err))
			case l.Err != nil:
				out = add(out, l.Err.Error())
			default:
				b, _ := json.Marshal(l.Line) // a linha é colada no deployer.json, e um "\[" cru ali não é JSON
				missing[l.Target] = add(missing[l.Target], string(b))
			}
		}
	}
	for _, n := range slices.Sorted(maps.Keys(missing)) {
		out = append(out, fmt.Sprintf("o próximo push para %q enviaria o que veio do servidor; acrescente ao exclude do deployer.json:", n))
		for i, l := range missing[n] {
			if i == listLimit && !verbose {
				out = append(out, more(len(missing[n])))
				break
			}
			out = append(out, "  "+l)
		}
	}
	if len(out) == 0 {
		return nil
	}
	if len(missing) > 0 {
		out = append(out, "excluir do push não apaga nada no servidor")
	}
	return leakError{out}
}

type jsonPull struct {
	Sources       []jsonPullSource `json:"sources"`
	Files         []jsonPullFile   `json:"files"`
	DownloadFiles int              `json:"download_files"`
	DownloadBytes int64            `json:"download_bytes"`
}

type jsonPullSource struct {
	Name           string    `json:"name"`
	State          string    `json:"state"`
	Error          string    `json:"error,omitempty"`
	Path           string    `json:"path"`
	To             string    `json:"to"`
	AvailableFiles int       `json:"available_files"`
	AvailableBytes int64     `json:"available_bytes"`
	Same           int       `json:"same"`
	Hooks          jsonHooks `json:"hooks"`
}

type jsonPullFile struct {
	Source     string     `json:"source"`
	Path       string     `json:"path"`
	Size       int64      `json:"size"`
	MTime      *time.Time `json:"mtime"` // null quando o alvo não informa data
	Action     string     `json:"action"`
	Reason     string     `json:"reason,omitempty"`     // só em conflict e refused
	Overwrites bool       `json:"overwrites,omitempty"` // conflito coberto pelo --force
}

// listed diz se it aparece na lista: os em dia só onde servem para saber qual é o atual.
func listed(s *pull.Source, it pull.Item) bool {
	return it.Action != pull.Same || s.Cfg.Latest > 0 || s.ByPath
}

func toJSONPull(srcs []*pull.Source) *jsonPull {
	p := &jsonPull{Sources: []jsonPullSource{}, Files: []jsonPullFile{}}
	for _, s := range srcs {
		js := jsonPullSource{Name: s.Cfg.Name, State: s.State, Path: s.Cfg.Path, To: s.Cfg.To, Hooks: newJSONHooks(s.Cfg.Hooks)}
		if s.State == pull.StateError { // os números ficaram pela metade
			js.Error = s.Err.Error()
			p.Sources = append(p.Sources, js)
			continue
		}
		js.AvailableFiles, js.AvailableBytes = s.AvailFiles, s.AvailBytes
		for _, it := range s.Items {
			switch it.Action {
			case pull.Same:
				js.Same++
			case pull.Download, pull.Verify:
				p.DownloadFiles++
				p.DownloadBytes = pull.AddBytes(p.DownloadBytes, it.Remote.Size)
			}
			if !listed(s, it) {
				continue
			}
			f := jsonPullFile{Source: s.Cfg.Name, Path: it.Remote.Path, Size: it.Remote.Size, Action: string(it.Action),
				Overwrites: it.Action == pull.Download && it.Force}
			if it.Remote.HasMTime {
				when := it.Remote.MTime.UTC()
				f.MTime = &when
			}
			if it.Action == pull.Conflict || it.Action == pull.Refused { // o download forçado guarda o motivo do conflito
				f.Reason = it.Reason
			}
			p.Files = append(p.Files, f)
		}
		p.Sources = append(p.Sources, js)
	}
	return p
}

func (a *app) printPull(srcs []*pull.Source, verbose bool) {
	conflicts, refused, failed, cmds := 0, 0, false, false
	for _, s := range srcs {
		if s.State == pull.StateError {
			failed = true
			continue
		}
		cmds = cmds || !s.Cfg.Hooks.Empty()
		head := fmt.Sprintf("%s: %s -> %s", esc(s.Cfg.Name), esc(s.Cfg.Path), esc(s.Cfg.To))
		if s.State == pull.StateHook {
			fmt.Fprintf(a.out, "%s (ainda não existe; o before a cria)\n", head)
			continue
		}
		asked, same, plain := 0, 0, 0
		var rows []string
		for _, it := range s.Items {
			if !it.Remote.Dir { // pasta recusada não está em AvailFiles
				asked++
			}
			sz, when := "  "+size(it.Remote.Size), ""
			if it.Remote.HasMTime {
				when = "  " + it.Remote.MTime.Local().Format("02/01/2006 15:04")
			}
			mark, rest := "!", "  "+it.Reason
			switch {
			case it.Action == pull.Download && it.Force:
				rest = sz + rest + "; será sobrescrito"
			case it.Action == pull.Download:
				if plain++; plain > listLimit && !verbose {
					continue
				}
				mark, rest = "+", sz+when
			case it.Action == pull.Verify:
				mark, rest = "?", sz+"  existe aqui, sem registro; será comparado"
			case it.Action == pull.Same:
				if same++; !listed(s, it) {
					continue
				}
				mark, rest = "=", sz+when+"  em dia"
			case it.Action == pull.Refused:
				refused++
			default:
				if conflicts++; it.Local.Mode().IsRegular() {
					rest = sz + rest + "; --force sobrescreve"
				}
			}
			rows = append(rows, fmt.Sprintf("  %s %s%s", mark, esc(it.Remote.Path), esc(rest)))
		}
		if plain > listLimit && !verbose {
			rows = append(rows, more(plain))
		}
		fmt.Fprintf(a.out, "%s (%d de %d", head, asked, s.AvailFiles)
		if same > 0 {
			fmt.Fprintf(a.out, "; %d em dia", same)
		}
		if s.Left > 0 {
			fmt.Fprint(a.out, "; --all mostra todos")
		}
		fmt.Fprintln(a.out, ")")
		for _, r := range rows {
			fmt.Fprintln(a.out, r)
		}
	}
	if cmds {
		fmt.Fprintln(a.out, "Comandos:")
		for _, s := range srcs {
			if s.State != pull.StateError {
				a.printCommands(esc(s.Cfg.Name)+" ", s.Cfg.Hooks)
			}
		}
	}
	p := toJSONPull(srcs)
	if p.DownloadFiles+conflicts+refused == 0 && !cmds && !failed {
		fmt.Fprintln(a.out, "Nada a baixar.")
		return
	}
	unit := "arquivos"
	if p.DownloadFiles == 1 {
		unit = "arquivo"
	}
	fmt.Fprintf(a.out, "A baixar: %d %s, %s", p.DownloadFiles, unit, size(p.DownloadBytes))
	if conflicts > 0 {
		fmt.Fprintf(a.out, ". Conflitos: %d", conflicts)
	}
	if refused > 0 {
		fmt.Fprintf(a.out, ". Recusados: %d", refused)
	}
	fmt.Fprintln(a.out)
}

// size escreve n como "4,3 MB" (base 1024).
func size(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v, u := float64(n), 0
	for ; v >= 1023.95 && u < len(units)-1; u++ { // 1023.95 já sairia como "1024,0"
		v /= 1024
	}
	if u == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return strings.Replace(fmt.Sprintf("%.1f %s", v, units[u]), ".", ",", 1)
}
