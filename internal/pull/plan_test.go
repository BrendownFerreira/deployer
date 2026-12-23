package pull

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

func TestClassify(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "f"), "12345")
	f, _ := os.Lstat(filepath.Join(dir, "f"))
	d, _ := os.Lstat(dir)
	link(t, t.TempDir(), filepath.Join(dir, "l"))
	l, _ := os.Lstat(filepath.Join(dir, "l"))
	t0 := time.Unix(1700000000, 0)
	remote := func(size int64, at time.Time) transport.Info {
		return transport.Info{Path: "f", Size: size, MTime: at, HasMTime: !at.IsZero()}
	}
	mine := &Rec{Size: 5, MTime: t0, LocalSize: 5, LocalMTime: f.ModTime()} // o local segue como veio
	other := &Rec{Size: 5, MTime: t0, LocalSize: 9, LocalMTime: f.ModTime()}
	older := &Rec{Size: 5, MTime: t0, LocalSize: 5, LocalMTime: f.ModTime().Add(-time.Hour)} // editado aqui sem mudar de tamanho
	utc := &Rec{Size: 5, MTime: t0.UTC(), LocalSize: 5, LocalMTime: f.ModTime().UTC()}
	for _, c := range []struct {
		name  string
		r     transport.Info
		local os.FileInfo
		rec   *Rec
		want  Action
	}{
		{"não existe", remote(5, t0), nil, nil, Download},
		{"não existe, com registro", remote(5, t0), nil, mine, Download},
		{"pasta no lugar, mesmo tamanho", remote(d.Size(), t0), d, nil, Conflict},
		{"link no lugar do arquivo", remote(l.Size(), t0), l, nil, Conflict},
		{"editado aqui, cresceu lá", remote(7, t0), f, older, Conflict},
		{"registro em outro fuso", remote(5, t0), f, utc, Same},
		{"em dia", remote(5, t0), f, mine, Same},
		{"cresceu lá", remote(7, t0), f, mine, Download},
		{"só a data mudou lá", remote(5, t0.Add(time.Second)), f, mine, Download},
		{"alvo sem data", remote(5, time.Time{}), f, mine, Same},
		{"alvo sem data, cresceu", remote(6, time.Time{}), f, mine, Download},
		{"sem registro, mesmo tamanho", remote(5, t0), f, nil, Verify},
		{"sem registro, outro tamanho", remote(7, t0), f, nil, Conflict},
		{"alterado aqui, mesmo tamanho", remote(5, t0), f, other, Verify},
		{"alterado aqui, outro tamanho", remote(7, t0), f, other, Conflict},
		{"tamanho inválido", remote(-1, t0), nil, nil, Refused}, // acima de MaxInt64 no servidor
		{"tamanho inválido, com registro", remote(-1, t0), f, mine, Refused},
	} {
		if got := Classify(c.r, c.local, c.rec); got.Action != c.want || (got.Reason != "") != (c.want == Conflict || c.want == Refused) {
			t.Errorf("%s: %s (%q), quero %s", c.name, got.Action, got.Reason, c.want)
		}
	}
}

func TestSourcePaths(t *testing.T) {
	cfg := &config.PullSource{Path: "a/b", To: "in/x"}
	dir, file := &Source{Cfg: cfg}, &Source{Cfg: cfg, File: true}
	for _, c := range []struct{ name, got, want string }{
		{"pasta From", dir.From("/srv", "c/d"), "/srv/a/b/c/d"},
		{"pasta Dir", dir.Dir(), "in/x"},
		{"pasta Name", dir.Name("c/d"), "c/d"},
		{"pasta Local", dir.Local("c/d"), "in/x/c/d"},
		{"arquivo From", file.From("/srv", "c/d"), "/srv/a/b"},
		{"arquivo Dir", file.Dir(), "in"},
		{"arquivo Name", file.Name("c/d"), "x"},
		{"arquivo Local", file.Local("c/d"), "in/x"},
	} {
		if c.got != c.want {
			t.Errorf("%s: %q, quero %q", c.name, c.got, c.want)
		}
	}
}
