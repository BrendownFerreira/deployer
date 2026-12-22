package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/local"
)

const secretMark = "MARCADOR-SECRETO-123"

// filesFx monta um alvo local com files {".env": origem}; a origem fica fora de src.
func filesFx(t *testing.T) (f fx, ext string) {
	t.Helper()
	ext = filepath.Join(t.TempDir(), "origem-privada.env")
	write(t, ext, secretMark)
	f = setup(t, func(_ map[string]any, tg map[string]any) { tg["files"] = map[string]any{".env": ext} })
	return f, ext
}

func filesPlan(t *testing.T, f fx) map[string]string {
	t.Helper()
	code, out, errs := run(t, false, "plan", "local", "--json", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("plan: código %d, stderr: %s", code, errs)
	}
	m := jsonOf(t, out)
	res := map[string]string{}
	for _, v := range m["plan"].(map[string]any)["files"].([]any) {
		e := v.(map[string]any)
		res[e["path"].(string)] = e["action"].(string)
	}
	return res
}

func TestFilesUploadedWith600AndOnlyWhenChanged(t *testing.T) {
	f, ext := filesFx(t)
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("push: %d %s", code, errs)
	}
	dst := filepath.Join(filepath.FromSlash(f.dst), ".env")
	if b, err := os.ReadFile(dst); err != nil || string(b) != secretMark {
		t.Fatalf("destino = %q, %v", b, err)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(dst); st.Mode().Perm() != 0o600 {
			t.Fatalf("modo = %v", st.Mode().Perm())
		}
	}
	_, out, _ := run(t, false, "plan", "local", "--json", "-c", f.cfg)
	m := jsonOf(t, out)
	if got := filesPlan(t, f); len(got) != 1 || got[".env"] != "same" {
		t.Fatalf("files = %v", got)
	}
	for _, u := range planList(t, m, "upload") {
		if u == ".env" {
			t.Fatalf(".env no upload: %s", out)
		}
	}
	write(t, ext, secretMark+"x")
	if got := filesPlan(t, f); got[".env"] != "upload" {
		t.Fatalf("files = %v", got)
	}
}

func TestFilesOverwritesUntrackedWithWarning(t *testing.T) {
	f, _ := filesFx(t)
	dst := filepath.Join(filepath.FromSlash(f.dst), ".env")
	write(t, dst, "manual")
	_, out, _ := run(t, false, "plan", "local", "--json", "-c", f.cfg)
	if l := planList(t, jsonOf(t, out), "untracked_overwritten"); len(l) != 1 || l[0] != ".env" {
		t.Fatalf("untracked_overwritten = %v", l)
	}
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("push: %d %s", code, errs)
	}
	if b, _ := os.ReadFile(dst); string(b) != secretMark {
		t.Fatalf("destino = %q", b)
	}
}

func TestFilesNeverDeletedEvenWithMirror(t *testing.T) {
	f, _ := filesFx(t)
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("push: %d %s", code, errs)
	}
	write(t, f.cfg, `{"targets":{"local":{"type":"local","path":"`+f.dst+`","state_dir":"`+f.stateDir+`"}}}`)
	trustCfg(t, f.cfg)
	if code, _, errs := run(t, false, "push", "local", "--yes", "--mirror", "-c", f.cfg); code != 0 {
		t.Fatalf("push --mirror: %d %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(filepath.FromSlash(f.dst), ".env")); err != nil {
		t.Fatalf(".env foi apagado: %v", err)
	}
}

func TestFilesConflictWithSource(t *testing.T) {
	f, ext := filesFx(t)
	write(t, filepath.Join(f.src, ".env"), "no source")
	if code, _, errs := run(t, false, "plan", "local", "-c", f.cfg); code != 2 || !strings.Contains(errs, "está em source e em files") {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	f2 := setup(t, func(c map[string]any, tg map[string]any) {
		tg["files"] = map[string]any{".env": ext}
		c["exclude"] = []string{".env"}
	})
	write(t, filepath.Join(f2.src, ".env"), "no source")
	if code, _, errs := run(t, false, "plan", "local", "-c", f2.cfg); code != 0 {
		t.Fatalf("com exclude: código %d, stderr: %s", code, errs)
	}
}

func TestFilesSourceNeverPrinted(t *testing.T) {
	f, ext := filesFx(t)
	code, out, errs := run(t, false, "push", "local", "--yes", "--json", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("push: %d %s", code, errs)
	}
	for _, s := range []string{out, errs} {
		if strings.Contains(s, ext) || strings.Contains(s, "origem-privada") || strings.Contains(s, secretMark) {
			t.Fatalf("vazou: %s", s)
		}
	}
	os.Remove(ext)
	code, out, errs = run(t, false, "plan", "local", "-c", f.cfg)
	if code != 2 || !strings.Contains(errs, `arquivo de files para ".env"`) || strings.Contains(errs+out, "origem-privada") {
		t.Fatalf("código %d\n%s\n%s", code, out, errs)
	}
}

func TestFilesNestedDestCreatesDirs(t *testing.T) {
	ext := filepath.Join(t.TempDir(), "k.env")
	write(t, ext, secretMark)
	f := setup(t, func(_ map[string]any, tg map[string]any) { tg["files"] = map[string]any{"cfg/sub/.env": ext} })
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("push: %d %s", code, errs)
	}
	if b, err := os.ReadFile(filepath.Join(filepath.FromSlash(f.dst), "cfg", "sub", ".env")); err != nil || string(b) != secretMark {
		t.Fatalf("destino = %q, %v", b, err)
	}
}

func planKeys(t *testing.T, f fx, keys ...string) map[string][]any {
	t.Helper()
	_, out, _ := run(t, false, "plan", "local", "--json", "-c", f.cfg)
	p := jsonOf(t, out)["plan"].(map[string]any)
	res := map[string][]any{}
	for _, k := range keys {
		res[k], _ = p[k].([]any)
	}
	return res
}

func TestFilesInExcludedFolderPlansNothingTwice(t *testing.T) {
	ext := filepath.Join(t.TempDir(), "k.env")
	write(t, ext, secretMark)
	f := setup(t, func(c map[string]any, tg map[string]any) {
		c["exclude"] = []string{"data/"}
		tg["files"] = map[string]any{"data/.env": ext}
	})
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("push: %d %s", code, errs)
	}
	for k, v := range planKeys(t, f, "mkdir", "upload", "chmod") {
		if len(v) != 0 {
			t.Fatalf("%s = %v, quer vazio", k, v)
		}
	}
}

func TestFilesRemovedKeepsParentFolders(t *testing.T) {
	ext := filepath.Join(t.TempDir(), "k.env")
	write(t, ext, secretMark)
	f := setup(t, func(_ map[string]any, tg map[string]any) { tg["files"] = map[string]any{"cfg/sub/.env": ext} })
	if code, _, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("push: %d %s", code, errs)
	}
	write(t, f.cfg, `{"targets":{"local":{"type":"local","path":"`+f.dst+`","state_dir":"`+f.stateDir+`"}}}`)
	trustCfg(t, f.cfg)
	if v := planKeys(t, f, "remove_dir")["remove_dir"]; len(v) != 0 {
		t.Fatalf("remove_dir = %v", v)
	}
}

func TestFilesTextModeNeverPrintsSource(t *testing.T) {
	f, ext := filesFx(t)
	code, out, errs := run(t, false, "push", "local", "--yes", "-v", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("push: %d %s", code, errs)
	}
	for _, s := range []string{out, errs} {
		if strings.Contains(s, ext) || strings.Contains(s, "origem-privada") || strings.Contains(s, secretMark) {
			t.Fatalf("vazou: %s", s)
		}
	}
}

// Uma pasta do destino de files que é link levaria o segredo para fora da raiz: plan e push recusam.
func TestFilesRefusesLinkedFolder(t *testing.T) {
	ext := filepath.Join(t.TempDir(), "k.env")
	write(t, ext, secretMark)
	f := setup(t, func(_ map[string]any, tg map[string]any) { tg["files"] = map[string]any{"cfg/sub/.env": ext} })
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.FromSlash(f.dst), 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir(t, outside, filepath.Join(filepath.FromSlash(f.dst), "cfg"))
	for _, args := range [][]string{{"plan", "local"}, {"push", "local", "--yes"}, {"push", "local", "--yes", "--mirror"}} {
		code, _, errs := run(t, false, append(args, "-c", f.cfg)...)
		if code != 1 || !strings.Contains(errs, `"cfg"`) || !strings.Contains(errs, "link") {
			t.Fatalf("%v: código %d, stderr: %s", args, code, errs)
		}
	}
	if l, _ := os.ReadDir(outside); len(l) != 0 {
		t.Fatalf("gravou através do link: %v", l)
	}
	if _, err := os.Lstat(filepath.Join(filepath.FromSlash(f.dst), "cfg")); err != nil {
		t.Fatalf("o link sumiu: %v", err)
	}
}

// ftpNoChmod imita o servidor FTP que recusa o SITE CHMOD no primeiro envio; com ok, ele aceita.
type ftpNoChmod struct {
	transport.Transport
	ok  bool
	off atomic.Bool
}

func (f *ftpNoChmod) Caps() transport.Caps {
	c := f.Transport.Caps()
	c.Chmod = !f.off.Load()
	return c
}

func (f *ftpNoChmod) Write(ctx context.Context, p string, r io.Reader, _ uint32) error {
	f.off.Store(!f.ok)
	return f.Transport.Write(ctx, p, r, 0)
}

func (f *ftpNoChmod) Chmod(context.Context, string, uint32) error {
	if f.ok {
		return nil
	}
	f.off.Store(true)
	return transport.ErrUnsupported
}

// Sem SITE CHMOD o envio segue, mas o aviso cita o arquivo de files que ficou sem o 600: no 1º envio, no push
// seguinte (em que ele já não é reenviado) e quando ele substitui um que tinha o modo certo.
func TestFilesWarnsWhenModeNotApplied(t *testing.T) {
	ext := filepath.Join(t.TempDir(), "k.env")
	write(t, ext, secretMark)
	f := setup(t, func(_ map[string]any, tg map[string]any) {
		tg["type"], tg["host"], tg["user"], tg["password_env"] = "ftp", "h.example", "u", "FTP_PW"
		tg["files"] = map[string]any{".env": ext}
	})
	t.Setenv("FTP_PW", "x")
	for i, ok := range []bool{false, false, true, false} {
		if i == 3 {
			write(t, ext, secretMark+"x")
		}
		env := Env{Connect: func(context.Context, *config.Target, bool) (transport.Transport, error) {
			return &ftpNoChmod{Transport: local.New(1), ok: ok}, nil
		}}
		code, _, errs := runIn(t, false, "", env, "push", "local", "--yes", "-c", f.cfg)
		if code != 0 || strings.Contains(errs, ".env: pode ter ficado sem a permissão 0600") == ok {
			t.Fatalf("push %d: código %d, stderr: %s", i, code, errs)
		}
		if strings.Contains(errs, "a.txt: pode ter ficado") {
			t.Fatalf("aviso para arquivo comum: %s", errs)
		}
	}
}

// Pasta da origem que é link no destino (junction no Windows): nada é gravado do outro lado, nem o files dentro dela.
func TestLinkedFolderAlsoInSourceIsNotWrittenThrough(t *testing.T) {
	ext := filepath.Join(t.TempDir(), "k.env")
	write(t, ext, secretMark)
	f := setup(t, func(_ map[string]any, tg map[string]any) { tg["files"] = map[string]any{"cfg/.env": ext} })
	write(t, filepath.Join(f.src, "cfg", "x.txt"), "x")
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.FromSlash(f.dst), 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir(t, outside, filepath.Join(filepath.FromSlash(f.dst), "cfg"))
	_, out, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg)
	if l, _ := os.ReadDir(outside); len(l) != 0 {
		t.Fatalf("gravou através do link: %v\n%s\n%s", l, out, errs)
	}
}
