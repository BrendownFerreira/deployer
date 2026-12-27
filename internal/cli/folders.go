package cli

import (
	"fmt"
	"maps"
	"slices"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/manifest"
	"github.com/BrendownFerreira/deployer/internal/plan"
)

// addFolders põe as pastas de folders em d.entries. Files marca o que o deployer nunca apaga, nem depois de sair do config.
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
