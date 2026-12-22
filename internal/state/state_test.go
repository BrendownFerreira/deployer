package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/manifest"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/local"
)

var ctx = context.Background()

func isolate(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	for _, k := range []string{"LOCALAPPDATA", "XDG_STATE_HOME", "XDG_CACHE_HOME", "HOME", "USERPROFILE"} {
		t.Setenv(k, tmp)
	}
	return tmp
}

func newLoc(t *testing.T) Location {
	t.Helper()
	return Location{T: local.New(1), Dir: filepath.ToSlash(filepath.Join(t.TempDir(), "id"))}
}

func names(t *testing.T, l Location, prefix string) []string {
	t.Helper()
	infos, err := l.T.List(ctx, l.Dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, i := range infos {
		if strings.HasPrefix(i.Path, prefix) {
			out = append(out, i.Path)
		}
	}
	return out
}

func TestSaveRotates(t *testing.T) {
	l := newLoc(t)
	for i := 1; i <= 7; i++ {
		if err := Save(ctx, l, &manifest.Manifest{Origin: fmt.Sprint(i)}, 5); err != nil {
			t.Fatal(err)
		}
	}
	if got := names(t, l, "manifest-"); len(got) != 5 {
		t.Fatalf("arquivos = %v", got)
	}
	m, _, err := Latest(ctx, l)
	if err != nil || m == nil || m.Origin != "7" || m.Format != 1 {
		t.Fatalf("Latest = %+v, %v", m, err)
	}
	var origins []string
	for _, n := range names(t, l, "manifest-") {
		b, err := os.ReadFile(filepath.Join(filepath.FromSlash(l.Dir), n))
		if err != nil {
			t.Fatal(err)
		}
		mm, err := manifest.Decode(b, n)
		if err != nil {
			t.Fatal(err)
		}
		origins = append(origins, mm.Origin)
	}
	if got := strings.Join(origins, ","); got != "3,4,5,6,7" {
		t.Fatalf("mantidos = %s, quer 3..7", got)
	}
}

func TestStrayManifestNameIgnored(t *testing.T) {
	l := newLoc(t)
	if err := l.T.Mkdir(ctx, l.Dir); err != nil {
		t.Fatal(err)
	}
	stray := transport.Join(l.Dir, "manifest-backup.json")
	if err := l.T.Write(ctx, stray, strings.NewReader("não é manifesto"), 0); err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for i := 1; i <= 3; i++ {
		if err := Save(c, l, &manifest.Manifest{Origin: fmt.Sprint(i)}, 1); err != nil {
			t.Fatal(err)
		}
	}
	if m, _, err := Latest(c, l); err != nil || m == nil || m.Origin != "3" {
		t.Fatalf("Latest = %+v, %v", m, err)
	}
	b, err := os.ReadFile(filepath.Join(filepath.FromSlash(l.Dir), "manifest-backup.json"))
	if err != nil || string(b) != "não é manifesto" {
		t.Fatalf("arquivo estranho alterado: %q, %v", b, err)
	}
}

func TestLatestEmpty(t *testing.T) {
	if m, _, err := Latest(ctx, newLoc(t)); m != nil || err != nil {
		t.Fatalf("got %+v, %v", m, err)
	}
}

func TestAppendLogTrims(t *testing.T) {
	l := newLoc(t)
	for i := 1; i <= 205; i++ {
		if err := AppendLog(ctx, l, map[string]int{"n": i}); err != nil {
			t.Fatal(err)
		}
	}
	rc, err := l.T.Read(ctx, transport.Join(l.Dir, "deploys.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	var lines []map[string]int
	dec := json.NewDecoder(rc)
	for dec.More() {
		var v map[string]int
		if err := dec.Decode(&v); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, v)
	}
	if len(lines) != 200 || lines[0]["n"] != 6 || lines[199]["n"] != 205 {
		t.Fatalf("len=%d primeira=%v última=%v", len(lines), lines[0], lines[len(lines)-1])
	}
}

func TestLockHeld(t *testing.T) {
	l := newLoc(t)
	rel, stale, err := Acquire(ctx, l, false, nil)
	if err != nil || stale != nil {
		t.Fatalf("Acquire = %v, %v", stale, err)
	}
	_, _, err = Acquire(ctx, l, false, nil)
	var el ErrLocked
	if !errors.As(err, &el) || el.Info.PID != os.Getpid() {
		t.Fatalf("err = %v", err)
	}
	if p, err := Peek(ctx, l); err != nil || p == nil || p.Token == "" {
		t.Fatalf("Peek = %+v, %v", p, err)
	}
	rel.Release()
	if p, err := Peek(ctx, l); err != nil || p != nil {
		t.Fatalf("depois de release: %+v, %v", p, err)
	}
	if _, _, err := Acquire(ctx, l, false, nil); err != nil {
		t.Fatalf("reabrir após release: %v", err)
	}
}

func TestLockForce(t *testing.T) {
	l := newLoc(t)
	if _, _, err := Acquire(ctx, l, false, nil); err != nil {
		t.Fatal(err)
	}
	rel, stale, err := Acquire(ctx, l, true, nil)
	if err != nil || stale == nil {
		t.Fatalf("force: %v, %v", stale, err)
	}
	rel.Release()
}

func TestLockStale(t *testing.T) {
	l := newLoc(t)
	if err := l.T.Mkdir(ctx, l.Dir); err != nil {
		t.Fatal(err)
	}
	old := LockInfo{Host: "outra", PID: 1, Time: time.Now().Add(-31 * time.Minute), Token: "x"}
	b, _ := json.Marshal(old)
	if err := l.T.Write(ctx, transport.Join(l.Dir, "lock"), strings.NewReader(string(b)), 0); err != nil {
		t.Fatal(err)
	}
	rel, stale, err := Acquire(ctx, l, false, nil)
	if err != nil || stale == nil || stale.Host != "outra" {
		t.Fatalf("stale=%+v err=%v", stale, err)
	}
	rel.Release()
}

func TestLocateFTPLocal(t *testing.T) {
	tmp := isolate(t)
	tg := &config.Target{Type: "ftp", Host: "h", Path: "/p"}
	l, err := Locate(ctx, tg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if l.Remote || l.Warning == "" {
		t.Fatalf("%+v", l)
	}
	if !strings.HasPrefix(l.Dir, filepath.ToSlash(tmp)) || !strings.HasSuffix(l.Dir, TargetID(tg)) {
		t.Fatalf("Dir = %s", l.Dir)
	}
}

func TestLocateStateDirNeedsRemote(t *testing.T) {
	isolate(t)
	if _, err := Locate(ctx, &config.Target{Type: "ftp", StateDir: "/s"}, nil); err == nil {
		t.Fatal("esperava erro com state_dir e sem transporte")
	}
}

func TestLocateStateDirAndSFTP(t *testing.T) {
	tmp := isolate(t)
	remote := local.New(1)
	tg := &config.Target{Type: "sftp", Host: "h", Path: "/p", StateDir: "/estado"}
	l, err := Locate(ctx, tg, remote)
	if err != nil || !l.Remote || l.Dir != "/estado/"+TargetID(tg) {
		t.Fatalf("%+v, %v", l, err)
	}
	tg.StateDir = ""
	l, err = Locate(ctx, tg, remote) // local.Home = UserHomeDir = tmp
	want := transport.Join(filepath.ToSlash(tmp), ".local/state/deployer", TargetID(tg))
	if err != nil || !l.Remote || l.Dir != want || l.Warning != "" {
		t.Fatalf("%+v, %v (want %s)", l, err, want)
	}
}

func TestTargetIDStable(t *testing.T) {
	tg := &config.Target{Type: "sftp", Host: "example.com", Port: 22, Path: "/var/www"}
	const want = "7a668ead2db4"
	if got := TargetID(tg); got != want {
		t.Fatalf("TargetID = %q, want %q", got, want)
	}
}

// Duas contas FTP no mesmo host e pasta são sites diferentes: um estado compartilhado
// faria o push de uma apagar os arquivos da outra.
func TestTargetIDIncludesUser(t *testing.T) {
	a := &config.Target{Type: "ftp", Host: "example.com", Port: 21, Path: "/public_html", User: "site1"}
	b := *a
	b.User = "site2"
	if TargetID(a) == TargetID(&b) {
		t.Fatalf("mesmo id %s para usuários diferentes", TargetID(a))
	}
}

// Um manifesto com nome no futuro distante não pode fazer o Save avançar segundo a segundo até ele.
func TestSaveAfterFarFutureName(t *testing.T) {
	l := newLoc(t)
	if err := l.T.Mkdir(ctx, l.Dir); err != nil {
		t.Fatal(err)
	}
	future := "manifest-99990101T000000Z.json"
	if err := l.T.Write(ctx, transport.Join(l.Dir, future), strings.NewReader(`{"format":1,"entries":[]}`), 0); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- Save(ctx, l, &manifest.Manifest{Origin: "novo"}, 5) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Save não terminou em 5 s")
	}
	got := names(t, l, "manifest-")
	if len(got) != 2 || got[1] != "manifest-99990101T000001Z.json" {
		t.Fatalf("manifestos = %v", got)
	}
	if m, _, err := Latest(ctx, l); err != nil || m == nil || m.Origin != "novo" {
		t.Fatalf("Latest = %+v, %v", m, err)
	}
}

// Um manifesto mais recente corrompido não pode travar plan e push para sempre: vira aviso e
// o plano trata o alvo como primeiro deploy (que não apaga nada sem --mirror).
func TestLatestCorruptIsWarning(t *testing.T) {
	l := newLoc(t)
	if err := Save(ctx, l, &manifest.Manifest{Origin: "ok"}, 5); err != nil {
		t.Fatal(err)
	}
	bad := "manifest-99990101T000000Z.json"
	if err := l.T.Write(ctx, transport.Join(l.Dir, bad), strings.NewReader("{truncado"), 0); err != nil {
		t.Fatal(err)
	}
	m, warn, err := Latest(ctx, l)
	if err != nil || m != nil || !strings.Contains(warn, bad) {
		t.Fatalf("Latest = %+v, %q, %v", m, warn, err)
	}
}
