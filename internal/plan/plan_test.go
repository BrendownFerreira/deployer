package plan

import (
	"reflect"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/manifest"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

var t0 = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func lf(p, hash string) manifest.Entry {
	return manifest.Entry{Path: p, Kind: manifest.File, Size: 3, Hash: hash, Mode: "0644"}
}

func ld(p string) manifest.Entry { return manifest.Entry{Path: p, Kind: manifest.Dir, Mode: "0755"} }

// pf é a entrada do manifesto anterior de um arquivo enviado com 3 bytes.
func pf(p, hash string) manifest.Entry {
	e := lf(p, hash)
	e.RSize, e.RMTime = 3, t0
	return e
}

func prev(es ...manifest.Entry) *manifest.Manifest { return &manifest.Manifest{Entries: es} }

func rf(p string) transport.Info {
	return transport.Info{Path: p, Size: 3, MTime: t0, HasMTime: true}
}

func rd(p string) transport.Info { return transport.Info{Path: p, Dir: true} }

func rem(is ...transport.Info) map[string]transport.Info {
	m := map[string]transport.Info{}
	for _, i := range is {
		m[i.Path] = i
	}
	return m
}

var caps = transport.Caps{MTime: true, Chmod: false, Parallel: 2}

func eq(t *testing.T, name string, got, want []string) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %v, quer %v", name, got, want)
	}
}

func TestNewFile(t *testing.T) {
	p := Build(Input{Local: []manifest.Entry{lf("a", "h")}, Prev: prev(), Remote: rem(), Caps: caps})
	eq(t, "Upload", p.Upload, []string{"a"})
	eq(t, "Drift", p.Drift, nil)
	eq(t, "Untracked", p.UntrackedOverwritten, nil)
	if p.FirstDeploy {
		t.Error("FirstDeploy com manifesto vazio não nil")
	}
}

func TestChangedHash(t *testing.T) {
	p := Build(Input{Local: []manifest.Entry{lf("a", "novo")}, Prev: prev(pf("a", "velho")), Remote: rem(rf("a")), Caps: caps})
	eq(t, "Upload", p.Upload, []string{"a"})
	eq(t, "Drift", p.Drift, nil)
}

func TestUnchanged(t *testing.T) {
	p := Build(Input{Local: []manifest.Entry{lf("a", "h")}, Prev: prev(pf("a", "h")), Remote: rem(rf("a")), Caps: caps})
	if !p.Empty() {
		t.Errorf("plano deveria estar vazio: %+v", p)
	}
}

func TestDriftStat(t *testing.T) {
	r := rf("a")
	r.Size = 9
	p := Build(Input{Local: []manifest.Entry{lf("a", "h")}, Prev: prev(pf("a", "h")), Remote: rem(r), Caps: caps})
	eq(t, "Upload", p.Upload, []string{"a"})
	eq(t, "Drift", p.Drift, []string{"a"})

	r = rf("a")
	r.MTime = t0.Add(time.Hour)
	p = Build(Input{Local: []manifest.Entry{lf("a", "h")}, Prev: prev(pf("a", "h")), Remote: rem(r), Caps: caps})
	eq(t, "Drift mtime", p.Drift, []string{"a"})
}

// Mudado dos dois lados: o push cobre o do destino, e o plano tem de dizer.
func TestDriftBothSides(t *testing.T) {
	r := rf("a")
	r.Size = 9
	for name, remote := range map[string]map[string]transport.Info{"mudou": rem(r), "sumiu": rem()} {
		p := Build(Input{Local: []manifest.Entry{lf("a", "novo")}, Prev: prev(pf("a", "h")), Remote: remote, Caps: caps})
		eq(t, "Upload "+name, p.Upload, []string{"a"})
		eq(t, "Drift "+name, p.Drift, []string{"a"})
	}
	p := Build(Input{Local: []manifest.Entry{lf("a", "novo")}, Prev: prev(pf("a", "h")), Remote: rem(rf("a")), Caps: caps})
	eq(t, "Upload", p.Upload, []string{"a"})
	eq(t, "Drift", p.Drift, nil)
}

func TestDriftMissing(t *testing.T) {
	p := Build(Input{Local: []manifest.Entry{lf("a", "h")}, Prev: prev(pf("a", "h")), Remote: rem(), Caps: caps})
	eq(t, "Upload", p.Upload, []string{"a"})
	eq(t, "Drift", p.Drift, []string{"a"})
}

func TestDeleteOwned(t *testing.T) {
	p := Build(Input{Prev: prev(pf("a", "h")), Remote: rem(rf("a")), Caps: caps})
	eq(t, "Delete", p.Delete, []string{"a"})
	eq(t, "Foreign", p.Foreign, nil)
}

func TestOwnedAlreadyGone(t *testing.T) {
	p := Build(Input{Prev: prev(pf("a", "h")), Remote: rem(), Caps: caps})
	if !p.Empty() {
		t.Errorf("plano deveria estar vazio: %+v", p)
	}
}

func TestForeignKept(t *testing.T) {
	p := Build(Input{Prev: prev(), Remote: rem(rf("x")), Caps: caps})
	eq(t, "Foreign", p.Foreign, []string{"x"})
	eq(t, "Delete", p.Delete, nil)
}

func TestForeignMirror(t *testing.T) {
	p := Build(Input{Prev: prev(), Remote: rem(rf("x"), rd("d")), Caps: caps, Mirror: true})
	eq(t, "Delete", p.Delete, []string{"x"})
	eq(t, "RemoveDir", p.RemoveDir, []string{"d"})
	eq(t, "Foreign", p.Foreign, nil)
}

func TestUntrackedOverwritten(t *testing.T) {
	p := Build(Input{Local: []manifest.Entry{lf("a", "h")}, Prev: prev(), Remote: rem(rf("a")), Caps: caps})
	eq(t, "Upload", p.Upload, []string{"a"})
	eq(t, "Untracked", p.UntrackedOverwritten, []string{"a"})
	eq(t, "Drift", p.Drift, nil)
}

func TestFirstDeployNoDeletes(t *testing.T) {
	p := Build(Input{Local: []manifest.Entry{lf("a", "h")}, Prev: nil, Remote: rem(rf("a"), rf("x"), rd("d")), Caps: caps})
	if !p.FirstDeploy {
		t.Error("FirstDeploy deveria ser true")
	}
	eq(t, "Upload", p.Upload, []string{"a"})
	eq(t, "Untracked", p.UntrackedOverwritten, []string{"a"})
	eq(t, "Delete", p.Delete, nil)
	eq(t, "RemoveDir", p.RemoveDir, nil)
	eq(t, "Foreign", p.Foreign, []string{"d", "x"})

	p = Build(Input{Prev: nil, Remote: rem(rf("x")), Caps: caps, Mirror: true})
	eq(t, "Delete mirror", p.Delete, []string{"x"})
}

func TestFTPSizeOnly(t *testing.T) {
	r := rf("a")
	r.MTime = t0.Add(time.Hour)
	c := transport.Caps{MTime: false}
	p := Build(Input{Local: []manifest.Entry{lf("a", "h")}, Prev: prev(pf("a", "h")), Remote: rem(r), Caps: c})
	if !p.Empty() {
		t.Errorf("sem mtime, só o tamanho conta: %+v", p)
	}
	r.Size = 9
	p = Build(Input{Local: []manifest.Entry{lf("a", "h")}, Prev: prev(pf("a", "h")), Remote: rem(r), Caps: c})
	eq(t, "Drift", p.Drift, []string{"a"})
}

func TestMkdirOrder(t *testing.T) {
	p := Build(Input{Local: []manifest.Entry{ld("a/b"), ld("a"), ld("c"), lf("a/b/f", "h")}, Prev: prev(), Remote: rem(rd("c")), Caps: caps})
	eq(t, "Mkdir", p.Mkdir, []string{"a", "a/b"})
}

func TestRemoveDirOrder(t *testing.T) {
	pv := prev(manifest.Entry{Path: "a", Kind: manifest.Dir}, manifest.Entry{Path: "a/b", Kind: manifest.Dir}, pf("a/b/f", "h"))
	p := Build(Input{Prev: pv, Remote: rem(rd("a"), rd("a/b"), rf("a/b/f")), Caps: caps})
	eq(t, "Delete", p.Delete, []string{"a/b/f"})
	eq(t, "RemoveDir", p.RemoveDir, []string{"a/b", "a"})
}

func TestRemoveDirKeepsForeignContent(t *testing.T) {
	pv := prev(manifest.Entry{Path: "a", Kind: manifest.Dir}, pf("a/f", "h"))
	p := Build(Input{Prev: pv, Remote: rem(rd("a"), rf("a/f"), rf("a/estranho")), Caps: caps})
	eq(t, "Delete", p.Delete, []string{"a/f"})
	eq(t, "RemoveDir", p.RemoveDir, nil)
	eq(t, "Foreign", p.Foreign, []string{"a/estranho"})
}

func TestChmodRuleChange(t *testing.T) {
	l := lf("d", "")
	l.Kind, l.Mode = manifest.Dir, "0775"
	pd := manifest.Entry{Path: "d", Kind: manifest.Dir, Mode: "0755"}
	c := transport.Caps{MTime: true, Chmod: true}
	p := Build(Input{Local: []manifest.Entry{l}, Prev: prev(pd), Remote: rem(rd("d")), Caps: c})
	if !reflect.DeepEqual(p.Chmod, []Chmod{{Path: "d", Mode: 0o775, Dir: true}}) {
		t.Errorf("Chmod = %+v", p.Chmod)
	}
	eq(t, "Drift", p.Drift, nil)
}

func TestChmodDriftRemote(t *testing.T) {
	d := ld("d")
	pd := manifest.Entry{Path: "d", Kind: manifest.Dir, Mode: "0755"}
	r := rd("d")
	r.Mode, r.HasMode = 0o700, true
	c := transport.Caps{MTime: true, Chmod: true}
	p := Build(Input{Local: []manifest.Entry{d}, Prev: prev(pd), Remote: rem(r), Caps: c})
	if !reflect.DeepEqual(p.Chmod, []Chmod{{Path: "d", Mode: 0o755, Dir: true}}) {
		t.Errorf("Chmod = %+v", p.Chmod)
	}
	eq(t, "Drift", p.Drift, []string{"d"})

	// regra mudou e o remoto ainda tem o modo antigo: não é divergência
	d.Mode = "0775"
	r.Mode = 0o755
	p = Build(Input{Local: []manifest.Entry{d}, Prev: prev(pd), Remote: rem(r), Caps: c})
	eq(t, "Drift regra", p.Drift, nil)
	if len(p.Chmod) != 1 {
		t.Errorf("Chmod = %+v", p.Chmod)
	}
}

func TestChmodNewDirAndUploadedFile(t *testing.T) {
	c := transport.Caps{MTime: true, Chmod: true}
	p := Build(Input{Local: []manifest.Entry{ld("d"), lf("d/f", "h")}, Prev: prev(), Remote: rem(), Caps: c})
	eq(t, "Mkdir", p.Mkdir, []string{"d"})
	if !reflect.DeepEqual(p.Chmod, []Chmod{{Path: "d", Mode: 0o755, Dir: true}}) {
		t.Errorf("pasta nova deve receber chmod, arquivo enviado não: %+v", p.Chmod)
	}
}

func TestNoChmodWhenUnsupported(t *testing.T) {
	d := ld("d")
	pd := manifest.Entry{Path: "d", Kind: manifest.Dir, Mode: "0700"}
	r := rd("d")
	r.Mode, r.HasMode = 0o600, true
	p := Build(Input{Local: []manifest.Entry{d}, Prev: prev(pd), Remote: rem(r), Caps: transport.Caps{MTime: true}})
	if len(p.Chmod) != 0 || len(p.Drift) != 0 {
		t.Errorf("sem Caps.Chmod não há chmod nem drift de modo: %+v", p)
	}
}

func TestRemoteSymlinkNotDeleted(t *testing.T) {
	s := rf("l")
	s.Symlink = true
	p := Build(Input{Prev: prev(), Remote: rem(s), Caps: caps})
	eq(t, "Foreign", p.Foreign, []string{"l"})
	eq(t, "Delete", p.Delete, nil)
	// owned por nome, mas virou symlink: continua sem apagar fora do mirror
	p = Build(Input{Prev: prev(pf("l", "h")), Remote: rem(s), Caps: caps})
	eq(t, "Foreign owned", p.Foreign, []string{"l"})
	eq(t, "Delete owned", p.Delete, nil)
	p = Build(Input{Prev: prev(), Remote: rem(s), Caps: caps, Mirror: true})
	eq(t, "Delete mirror", p.Delete, []string{"l"})
}

func TestKindMismatch(t *testing.T) {
	// destino tem pasta onde a origem tem arquivo: envia (vai falhar alto), reporta, nunca apaga sem mirror
	p := Build(Input{Local: []manifest.Entry{lf("a", "h")}, Prev: prev(), Remote: rem(rd("a")), Caps: caps})
	eq(t, "Upload", p.Upload, []string{"a"})
	eq(t, "Foreign", p.Foreign, []string{"a"})
	eq(t, "RemoveDir", p.RemoveDir, nil)
	eq(t, "Untracked", p.UntrackedOverwritten, nil)
	p = Build(Input{Local: []manifest.Entry{lf("a", "h")}, Prev: prev(), Remote: rem(rd("a")), Caps: caps, Mirror: true})
	eq(t, "RemoveDir mirror", p.RemoveDir, []string{"a"})
	eq(t, "Foreign mirror", p.Foreign, nil)

	// origem tem pasta onde o destino tem arquivo
	p = Build(Input{Local: []manifest.Entry{ld("a")}, Prev: prev(), Remote: rem(rf("a")), Caps: caps})
	eq(t, "Mkdir", p.Mkdir, []string{"a"})
	eq(t, "Foreign dir", p.Foreign, []string{"a"})
	eq(t, "Delete dir", p.Delete, nil)
}

func TestOrderingAndEmpty(t *testing.T) {
	p := Build(Input{Local: []manifest.Entry{lf("z", "h"), lf("b", "h")}, Prev: prev(), Remote: rem(), Caps: caps})
	eq(t, "Upload", p.Upload, []string{"b", "z"})
	if p.Empty() || !(Plan{FirstDeploy: true}).Empty() {
		t.Error("Empty deve ignorar FirstDeploy e olhar as listas")
	}
}

func TestChmodUnchangedFile(t *testing.T) {
	c := transport.Caps{MTime: true, Chmod: true}
	l := lf("a", "h")
	l.Mode = "0664"
	pe := pf("a", "h") // Prev.Mode 0644
	p := Build(Input{Local: []manifest.Entry{l}, Prev: prev(pe), Remote: rem(rf("a")), Caps: c})
	if !reflect.DeepEqual(p.Chmod, []Chmod{{Path: "a", Mode: 0o664}}) {
		t.Errorf("Chmod = %+v", p.Chmod)
	}
	eq(t, "Upload", p.Upload, nil)
	eq(t, "Drift", p.Drift, nil)
}

var capsChmod = transport.Caps{MTime: true, Chmod: true}

func TestKindMismatchNoChmod(t *testing.T) {
	// pasta local sobre arquivo estrangeiro: nada de chmod em caminho que o plano lista como Foreign
	p := Build(Input{Local: []manifest.Entry{ld("a")}, Prev: prev(), Remote: rem(rf("a")), Caps: capsChmod})
	eq(t, "Foreign", p.Foreign, []string{"a"})
	if len(p.Chmod) != 0 {
		t.Errorf("Chmod em caminho Foreign: %+v", p.Chmod)
	}
}

func TestOwnedKindMustMatch(t *testing.T) {
	// manifesto diz arquivo, destino tem pasta vazia: não é nosso
	p := Build(Input{Prev: prev(pf("a", "h")), Remote: rem(rd("a")), Caps: caps})
	eq(t, "RemoveDir", p.RemoveDir, nil)
	eq(t, "Foreign", p.Foreign, []string{"a"})
	// manifesto diz pasta, destino tem arquivo
	p = Build(Input{Prev: prev(manifest.Entry{Path: "a", Kind: manifest.Dir}), Remote: rem(rf("a")), Caps: caps})
	eq(t, "Delete", p.Delete, nil)
	eq(t, "Foreign dir->file", p.Foreign, []string{"a"})
}

func TestRemoteSymlinkOverLocalDir(t *testing.T) {
	s := transport.Info{Path: "a", Symlink: true}
	in := Input{Local: []manifest.Entry{ld("a"), ld("a/b"), lf("a/f", "h")}, Prev: prev(), Remote: rem(s), Caps: capsChmod}
	p := Build(in)
	if len(p.Mkdir)+len(p.Upload)+len(p.Chmod)+len(p.Delete) != 0 {
		t.Errorf("nada pode ser escrito através do symlink: %+v", p)
	}
	eq(t, "Drift", p.Drift, []string{"a"})
	eq(t, "Foreign", p.Foreign, []string{"a"})
	in.Mirror = true
	p = Build(in)
	eq(t, "Delete mirror", p.Delete, []string{"a"})
	eq(t, "Foreign mirror", p.Foreign, []string{"a"})
	if len(p.Mkdir)+len(p.Upload)+len(p.Chmod) != 0 {
		t.Errorf("mirror também não escreve: %+v", p)
	}
}

func TestRemoteSymlinkOverLocalFile(t *testing.T) {
	s := rf("a") // mesmo tamanho e data gravados
	s.Symlink = true
	l := lf("a", "h")
	l.Mode = "0664"
	p := Build(Input{Local: []manifest.Entry{l}, Prev: prev(pf("a", "h")), Remote: rem(s), Caps: capsChmod})
	eq(t, "Upload", p.Upload, []string{"a"})
	eq(t, "Drift", p.Drift, []string{"a"})
	if len(p.Chmod) != 0 {
		t.Errorf("chmod seguiria o symlink: %+v", p.Chmod)
	}
}

func TestUnparsableModeNoChmod(t *testing.T) {
	d := ld("d")
	d.Mode = "zz"
	p := Build(Input{Local: []manifest.Entry{d}, Prev: prev(), Remote: rem(), Caps: capsChmod})
	eq(t, "Mkdir", p.Mkdir, []string{"d"})
	if len(p.Chmod) != 0 {
		t.Errorf("Chmod = %+v", p.Chmod)
	}
}

// Renomear mudando só maiúsculas (Foo.txt -> foo.txt): num destino que ignora maiúsculas os dois
// nomes são o mesmo arquivo, e apagar o antigo depois do envio apagaria o novo. Vale para pastas.
func TestCaseOnlyRenameIsNotDeleted(t *testing.T) {
	for _, mirror := range []bool{false, true} {
		p := Build(Input{
			Local:  []manifest.Entry{lf("foo.txt", "h"), ld("assets"), lf("assets/x.css", "h")},
			Prev:   prev(pf("Foo.txt", "h"), ld("Assets"), pf("Assets/x.css", "h")),
			Remote: rem(rf("Foo.txt"), rd("Assets"), rf("Assets/x.css")),
			Caps:   caps, Mirror: mirror,
		})
		eq(t, "Upload", p.Upload, []string{"assets/x.css", "foo.txt"})
		eq(t, "Delete", p.Delete, nil)
		eq(t, "RemoveDir", p.RemoveDir, nil)
	}
}

func TestFilesEntryNeverDeleted(t *testing.T) {
	pe := pf(".env", "h")
	pe.Files = true
	for _, mirror := range []bool{false, true} {
		p := Build(Input{Prev: prev(pe), Remote: rem(rf(".env")), Mirror: mirror})
		eq(t, "delete", p.Delete, nil)
		eq(t, "foreign", p.Foreign, []string{".env"})
	}
}

func TestFilesEntryReplacedByLocalDirIsForeign(t *testing.T) {
	pe := pf(".env", "h")
	pe.Files = true
	for _, mirror := range []bool{false, true} {
		p := Build(Input{Local: []manifest.Entry{ld(".env")}, Prev: prev(pe), Remote: rem(rf(".env")), Mirror: mirror})
		eq(t, "delete", p.Delete, nil)
		eq(t, "foreign", p.Foreign, []string{".env"})
	}
}
