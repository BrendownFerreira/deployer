package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/manifest"
	"github.com/BrendownFerreira/deployer/internal/plan"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// addFolders põe em d.entries as pastas de folders e as que ficam acima de um link. Files marca o que o deployer nunca apaga, nem depois de sair do config.
func (d *deploy) addFolders() error {
	kinds := make(map[string]manifest.Kind, len(d.entries))
	have := make(map[string]bool, len(d.entries))
	for _, e := range d.entries {
		kinds[e.Path], have[e.Path] = e.Kind, true
	}
	for _, f := range slices.Sorted(maps.Keys(d.cfg.Folders)) {
		for p, k := range kinds {
			if _, ok := below(p, f, false); ok && k == manifest.File {
				return fmt.Errorf("%w: folders: %q precisa de uma pasta, e %q é um arquivo na origem", config.ErrConfig, f, p)
			}
		}
		mode, err := d.r.FolderMode(f, d.cfg.Folders[f].Mode)
		if err != nil {
			return fmt.Errorf("%w: folders: %q: %v", config.ErrConfig, f, err)
		}
		d.fdirs = append(d.fdirs, addDirs(f, d.r, have, &d.entries)...)
		e := d.entry(f)
		e.Mode, e.Files = manifest.ModeString(mode), true
	}
	for l := range d.cfg.Symlinks {
		d.fdirs = append(d.fdirs, addDirs(path.Dir(l), d.r, have, &d.entries)...)
	}
	return nil
}

func (d *deploy) entry(p string) *manifest.Entry {
	return &d.entries[slices.IndexFunc(d.entries, func(e manifest.Entry) bool { return e.Path == p })]
}

// keepFolders deixa com o modo que tem a pasta com if_exists "keep" que já existe. O histórico guarda "" só quando
// ela foi criada e o chmod falhou: aí o modo pedido ainda está por aplicar.
func (d *deploy) keepFolders() {
	var prev map[string]*manifest.Entry
	if d.prev != nil {
		prev = d.prev.Index()
	}
	for f, c := range d.cfg.Folders {
		i, ok := d.remote[f]
		if pe := prev[f]; !c.Keep || !ok || !i.Dir || i.HasMode && pe != nil && pe.Files && pe.Mode == "" {
			continue
		}
		if d.kept == nil {
			d.kept = map[string]bool{}
		}
		d.kept[f] = true
		d.entry(f).Mode = ""
		if i.HasMode {
			d.entry(f).Mode = manifest.ModeString(i.Mode)
		}
	}
}

// dirKey é a chave do config que precisa da pasta dir no destino.
func (d *deploy) dirKey(dir string) string {
	for f := range d.cfg.Folders {
		if _, ok := below(dir, f, false); ok {
			return "folders"
		}
	}
	for l := range d.cfg.Symlinks {
		if _, ok := below(dir, l, false); ok {
			return "symlinks"
		}
	}
	return d.cfg.FilesKey()
}

func (d *deploy) foldersPlan() []jsonFolder {
	out := []jsonFolder{}
	for _, f := range slices.Sorted(maps.Keys(d.cfg.Folders)) {
		act := "same"
		if slices.Contains(d.p.Mkdir, f) {
			act = "create"
		} else if slices.ContainsFunc(d.p.Chmod, func(c plan.Chmod) bool { return c.Path == f }) {
			act = "chmod"
		}
		out = append(out, jsonFolder{f, d.cfg.Folders[f].Mode, act})
	}
	return out
}

var asideName = regexp.MustCompile(`^\.old(-\d+)?$`)

// planLinks consulta cada link de symlinks no destino e decide o que fazer. Também tira de d.remote as cópias que
// if_exists "backup" fez: para o plano elas não são sobra a apagar.
func (d *deploy) planLinks(guard stateGuard, undecided bool) (out []plan.Link, err error) {
	if len(d.cfg.Symlinks) == 0 {
		return nil, nil
	}
	lk, ok := d.t.(transport.Linker)
	if !ok {
		return nil, errors.New("symlinks: este destino não cria links")
	}
	at := func(p string) string { return transport.Join(d.tg.Path, p) }
	for _, p := range slices.Sorted(maps.Keys(d.cfg.Symlinks)) {
		c := d.cfg.Symlinks[p]
		for up := path.Dir(p); up != "."; up = path.Dir(up) {
			if d.remote[up].Symlink {
				return nil, fmt.Errorf("symlinks: %q fica dentro de %q, que no destino é um link", p, up)
			}
		}
		if slices.ContainsFunc(guard.rels, func(s string) bool { return strings.HasPrefix(s+"/", guard.fold(p)+"/") }) {
			return nil, fmt.Errorf("%w: symlinks: o histórico (state_dir) fica dentro de %q; mude um dos dois", config.ErrConfig, p)
		}
		l := plan.Link{Path: p, To: c.To}
		i, err := d.t.Stat(d.ctx, at(p))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			l.Action = plan.LinkCreate
		case err != nil:
			return nil, fmt.Errorf("stat de %s: %w", p, err)
		case i.Symlink:
			if l.Cur, err = lk.Readlink(d.ctx, at(p)); err != nil {
				return nil, fmt.Errorf("para onde aponta o link %s: %w", p, err)
			}
			l.Action = plan.LinkUpdate
			if l.Cur == l.To || d.tg.Type == "local" && l.Cur == filepath.ToSlash(l.To) {
				l.Action = plan.LinkSame
				// no Windows, o link criado antes de o alvo existir não abre a pasta que nasceu depois: é refeito
				if _, err := d.t.Follow(d.ctx, at(p)); err != nil && runtime.GOOS == "windows" {
					to := l.To
					if !transport.IsAbs(to) {
						to = transport.Join(path.Dir(at(p)), to)
					}
					if _, err := d.t.Follow(d.ctx, to); err == nil {
						l.Action = plan.LinkUpdate
					}
				}
			}
		case c.IfExists == "":
			return nil, fmt.Errorf(`symlinks: já existe %q no destino, e não é um link; diga o que fazer com if_exists: "backup" (muda o nome), "replace" (apaga) ou "keep" (deixa como está)`, p)
		case c.IfExists == "keep":
			l.Action = plan.LinkKeep
		case undecided:
			return nil, fmt.Errorf("%w: symlinks: não dá para saber se o histórico (state_dir) fica dentro de %q; use caminhos absolutos em path e state_dir", config.ErrConfig, p)
		default:
			l.Action, l.Dir = c.IfExists, i.Dir
			if l.Aside, err = d.freeName(p, out); err != nil {
				return nil, err
			}
			if l.Action == plan.LinkReplace && i.Dir {
				in, err := d.t.List(d.ctx, at(p), nil)
				if err != nil {
					return nil, err
				}
				for _, e := range in {
					l.Items = append(l.Items, e.Path)
				}
				plan.SortDeep(l.Items, true)
			}
		}
		out = append(out, l)
	}
	d.hideBackups()
	return out, nil
}

// freeName é o primeiro nome livre entre p.old, p.old-2, p.old-3...
func (d *deploy) freeName(p string, links []plan.Link) (string, error) {
	used := map[string]bool{} // o que este push ainda vai criar
	for _, e := range d.entries {
		used[strings.ToLower(e.Path)] = true
	}
	for l := range d.cfg.Symlinks {
		used[strings.ToLower(l)] = true
	}
	for _, l := range links {
		used[strings.ToLower(l.Aside)] = true
	}
	for n := 1; ; n++ {
		name := p + ".old"
		if n > 1 {
			name += fmt.Sprintf("-%d", n)
		}
		if used[strings.ToLower(name)] {
			continue
		}
		switch _, err := d.t.Stat(d.ctx, transport.Join(d.tg.Path, name)); {
		case errors.Is(err, fs.ErrNotExist):
			return name, nil
		case err != nil:
			return "", fmt.Errorf("stat de %s: %w", name, err)
		}
	}
}

// protected são os caminhos fora da listagem que o destino pode ter com outras maiúsculas: --mirror não os apaga.
func (d *deploy) protected() []string {
	return slices.Concat(slices.Collect(maps.Keys(d.cfg.Symlinks)), slices.Collect(maps.Keys(d.cfg.KeepFiles)))
}

// ready tira do plano o link cujo alvo este mesmo push apaga, como uma pasta que hoje é link e o --mirror remove
// para o próximo push criar de verdade: até lá o que está no lugar do link continua servindo.
func (d *deploy) ready(links []plan.Link, p plan.Plan) []plan.Link {
	return slices.DeleteFunc(links, func(l plan.Link) bool {
		to, fold := path.Join(path.Dir(l.Path), l.To), d.tg.Type == "local" && runtime.GOOS == "windows"
		if transport.IsAbs(l.To) {
			root, abs := d.tg.Path, l.To
			if d.tg.Type == "local" { // no Windows o path vem com "\"
				root, abs = filepath.ToSlash(root), filepath.ToSlash(abs)
			}
			to, _ = below(root, transport.Join(abs), fold)
		}
		i := slices.IndexFunc(slices.Concat(p.Delete, p.RemoveDir), func(del string) bool { _, ok := below(del, to, fold); return ok })
		if !l.Todo() || i < 0 {
			return false
		}
		d.warn(fmt.Sprintf("symlinks: %s fica para o próximo push, porque este apaga %s, para onde ele aponta", l.Path, slices.Concat(p.Delete, p.RemoveDir)[i]))
		return true
	})
}

func (d *deploy) hideBackups() {
	known := make(map[string]bool, len(d.entries)) // o que é nosso segue as regras de sempre
	for _, e := range d.entries {
		known[e.Path] = true
	}
	if d.prev != nil {
		for _, e := range d.prev.Entries {
			known[e.Path] = true
		}
	}
	for l, c := range d.cfg.Symlinks {
		if c.IfExists != plan.LinkBackup {
			continue
		}
		maps.DeleteFunc(d.remote, func(p string, _ transport.Info) bool {
			rest, ok := strings.CutPrefix(p, l)
			rest, _, _ = strings.Cut(rest, "/")
			return ok && asideName.MatchString(rest) && !known[p]
		})
	}
}

func linksPlan(links []plan.Link) []jsonLink {
	out := []jsonLink{}
	for _, l := range links {
		j := jsonLink{Path: l.Path, To: l.To, Action: l.Action}
		if l.Action == plan.LinkBackup {
			j.Backup = l.Aside
		}
		if n := len(l.Items); l.Action == plan.LinkReplace && l.Dir {
			j.Items = &n
		}
		out = append(out, j)
	}
	return out
}

// linkShown é a linha de um link no plano.
func linkShown(l plan.Link) string {
	what := "o arquivo que está"
	if l.Dir {
		what = "a pasta que está"
	}
	line := l.Path + " → " + l.To
	switch l.Action {
	case plan.LinkCreate:
		return "+ " + line
	case plan.LinkUpdate:
		return "~ " + line + " (hoje aponta para " + l.Cur + ")"
	case plan.LinkKeep:
		return "= " + line + " (não criado: já existe outra coisa no lugar, e if_exists é keep)"
	case plan.LinkBackup:
		return "! " + line + " (" + what + " lá vira " + l.Aside + ")"
	case plan.LinkReplace:
		if l.Dir {
			return fmt.Sprintf("! %s (APAGA %s lá, com %d itens)", line, what, len(l.Items))
		}
		return "! " + line + " (APAGA " + what + " lá)"
	}
	return "= " + line
}
