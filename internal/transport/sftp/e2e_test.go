package sftp_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/cli"
	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/sftp"
)

// O bloco pull é o da §4 de docs/design/pull.md, inteiro.
const e2ePull = `{
  "database": { "path": "storage/app/private/backups/database", "latest": 1 },
  "files":    { "path": "storage/app/private/backups/system", "latest": 1 },
  "logs":     { "path": "storage/logs", "to": "storage/logs/prod", "exclude": [".gitignore"] },
  "dump": {
    "path": "storage/app/dump",
    "hooks": {
      "remote": {
        "before": ["umask 077; rm -rf storage/app/dump && mkdir -p storage/app/dump && ./scripts/dump.sh > storage/app/dump/parcial && mv storage/app/dump/parcial storage/app/dump/banco-$(date +%F-%H%M).sql.gz"],
        "after": ["rm -rf storage/app/dump"]
      }
    }
  }
}`

type e2eOut struct {
	Plan struct {
		Sources []struct {
			Name      string `json:"name"`
			State     string `json:"state"`
			Available int    `json:"available_files"`
		} `json:"sources"`
		Files []struct{ Source, Path, Action string } `json:"files"`
		// só no plan do push
		Upload []string `json:"upload"`
		Mkdir  []string `json:"mkdir"`
	} `json:"plan"`
	Result struct {
		Downloaded []struct{ Source, Path string } `json:"downloaded"`
		Verified   []struct{ Source, Path string } `json:"verified"`
		Failed     []struct{ Path, Op string }     `json:"failed"`
		Hooks      []struct{ Source string }       `json:"hooks"`
	} `json:"result"`
}

func TestE2EPullDesignCase(t *testing.T) {
	tmp := t.TempDir()
	for _, k := range []string{"LOCALAPPDATA", "XDG_STATE_HOME", "XDG_CACHE_HOME", "HOME", "USERPROFILE"} {
		t.Setenv(k, tmp)
	}
	ctx := context.Background()
	proj := filepath.Join(tmp, "src")

	const dumpDir = "/srv/storage/app/dump"
	const dumpName = "banco-2026-12-22-0300.sql.gz"
	dump := make([]byte, 3<<20)
	rand.Read(dump)

	var mu sync.Mutex
	var cmds []string
	var connect func(context.Context, *config.Target, bool) (transport.Transport, error)
	dial := func() (transport.Transport, error) {
		return connect(ctx, &config.Target{Name: "prod", Type: "sftp", User: "u", Concurrency: 3}, false)
	}
	// roda na goroutine do servidor: só Errorf
	connect = sftp.E2E(t, func(cmd string, _ io.Writer) int {
		mu.Lock()
		cmds = append(cmds, cmd)
		mu.Unlock()
		tr, err := dial()
		if err != nil {
			t.Errorf("hook: %v", err)
			return 1
		}
		defer tr.Close()
		if strings.Contains(cmd, "dump.sh") {
			err = errors.Join(tr.Mkdir(ctx, dumpDir), tr.Write(ctx, dumpDir+"/"+dumpName, bytes.NewReader(dump), 0o600))
		} else {
			err = errors.Join(tr.Remove(ctx, dumpDir+"/"+dumpName), tr.Remove(ctx, dumpDir))
		}
		if err != nil {
			t.Errorf("hook %q: %v", cmd, err)
			return 1
		}
		return 0
	})

	srv, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	put := func(rel, body string) {
		t.Helper()
		p := "/srv/" + rel
		if err := srv.Mkdir(ctx, p[:strings.LastIndex(p, "/")]); err != nil {
			t.Fatal(err)
		}
		if err := srv.Write(ctx, p, strings.NewReader(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"20", "21", "22"} {
		put("storage/app/private/backups/database/2026-12-"+d+".sql.gz", "backup "+d)
	}
	put("storage/app/private/backups/system/2026-12-22.tar.gz", "pacote")
	put("storage/logs/laravel.log", "linha 1\n")
	put("storage/logs/worker.log", "fila 1\n")
	put("storage/logs/.gitignore", "*\n")

	local := func(rel string) string { return filepath.Join(proj, filepath.FromSlash(rel)) }
	writeLocal := func(rel, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(local(rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(local(rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	has := func(rel, want string) {
		t.Helper()
		b, err := os.ReadFile(local(rel))
		if err != nil || string(b) != want {
			t.Errorf("%s: %d bytes, %v; queria %d bytes iguais aos do servidor", rel, len(b), err, len(want))
		}
	}

	deployer := func(args ...string) (int, string, string) {
		t.Helper()
		var out, errb bytes.Buffer
		code := cli.MainEnv(append(args, "-c", local("deployer.json")), strings.NewReader(""), &out, &errb,
			cli.Env{IsTTY: func() bool { return false }, Getenv: os.Getenv, Now: time.Now, Connect: connect})
		return code, out.String(), errb.String()
	}
	writeConfig := func(exclude string) {
		t.Helper()
		writeLocal("deployer.json", `{`+exclude+`"targets":{"prod":{"type":"sftp","host":"h.example","user":"u","path":"/srv","state_dir":"/state","pull":`+e2ePull+`}}}`)
		if code, out, errs := deployer("trust"); code != 0 {
			t.Fatalf("trust: %d %s %s", code, out, errs)
		}
	}
	step := func(want int, args ...string) (r e2eOut) {
		t.Helper()
		code, out, errs := deployer(append(args, "--json")...)
		if code != want {
			t.Fatalf("%v: saída %d, queria %d\n%s\n%s", args, code, want, out, errs)
		}
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return r
	}
	ran := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(cmds)
	}
	writeConfig(`"exclude":["/storage/"],`)

	// 1: dry-run
	r := step(0, "pull", "prod", "--dry-run")
	states, avail := map[string]string{}, map[string]int{}
	for _, s := range r.Plan.Sources {
		states[s.Name], avail[s.Name] = s.State, s.Available
	}
	var database []string
	for _, f := range r.Plan.Files {
		if f.Source == "database" {
			database = append(database, f.Action+" "+f.Path)
		}
	}
	if states["dump"] != "created_by_hook" || avail["database"] != 3 || !slices.Equal(database, []string{"download 2026-12-22.sql.gz"}) {
		t.Fatalf("plano: %v %v %v", states, avail, database)
	}
	if c := ran(); len(c) != 0 {
		t.Fatalf("o dry-run rodou %v", c)
	}
	if e, err := os.ReadDir(proj); err != nil || len(e) != 1 {
		t.Fatalf("o dry-run gravou no projeto: %v %v", e, err)
	}
	stateDir, err := paths.StateDir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "pull")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("o dry-run gravou o registro: %v", err)
	}

	// 2: tudo
	r = step(0, "pull", "prod", "--yes")
	if len(r.Result.Downloaded) != 5 {
		t.Errorf("downloaded: %v", r.Result.Downloaded)
	}
	has("storage/app/private/backups/database/2026-12-22.sql.gz", "backup 22")
	has("storage/app/private/backups/system/2026-12-22.tar.gz", "pacote")
	has("storage/logs/prod/laravel.log", "linha 1\n")
	has("storage/logs/prod/worker.log", "fila 1\n")
	has("storage/app/dump/"+dumpName, string(dump))
	if _, err := os.Lstat(local("storage/logs/prod/.gitignore")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf(".gitignore do servidor veio: %v", err)
	}
	if _, err := srv.Stat(ctx, dumpDir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("o dump segue no servidor: %v", err)
	}
	if h := r.Result.Hooks; len(h) != 2 || h[0].Source != "dump" || h[1].Source != "dump" {
		t.Errorf("hooks: %v", h)
	}

	// 3: repetir
	if r = step(0, "pull", "prod", "database", "logs", "--yes"); len(r.Result.Downloaded)+len(r.Result.Verified) != 0 {
		t.Errorf("repetido baixou %v, conferiu %v", r.Result.Downloaded, r.Result.Verified)
	}

	// 4: um cresce no servidor, o outro é editado aqui
	put("storage/logs/laravel.log", "linha 1\nlinha 2\n")
	writeLocal("storage/logs/prod/worker.log", "editado aqui, outro tamanho\n")
	r = step(1, "pull", "prod", "logs", "--yes")
	has("storage/logs/prod/laravel.log", "linha 1\nlinha 2\n")
	has("storage/logs/prod/worker.log", "editado aqui, outro tamanho\n")
	if f := r.Result.Failed; len(f) != 1 || f[0].Path != "logs/worker.log" || f[0].Op != "conflict" {
		t.Errorf("failed: %v", f)
	}

	// 5: --force
	step(0, "pull", "prod", "logs/worker.log", "--force", "--yes")
	has("storage/logs/prod/worker.log", "fila 1\n")

	// 6: o push não leva o que veio
	writeLocal("index.php", "<?php\n")
	r = step(0, "plan", "prod")
	if !slices.Contains(r.Plan.Upload, "index.php") {
		t.Errorf("upload: %v", r.Plan.Upload)
	}
	for _, p := range append(r.Plan.Upload, r.Plan.Mkdir...) {
		if p == "storage" || strings.HasPrefix(p, "storage/") {
			t.Errorf("o push levaria %s", p)
		}
	}

	// 7: sem o exclude
	writeConfig("")
	code, out, errs := deployer("pull", "prod", "logs", "--yes")
	if code != 2 || !strings.Contains(errs, `"/storage/logs/prod/"`) {
		t.Errorf("sem exclude: %d\n%s\n%s", code, out, errs)
	}
}
