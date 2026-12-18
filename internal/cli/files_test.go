package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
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
