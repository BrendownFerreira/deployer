package pull

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/match"
)

func excl(t *testing.T, target string, pats ...string) PushExclude {
	t.Helper()
	m, err := match.New(pats)
	if err != nil {
		t.Fatal(err)
	}
	return PushExclude{Target: target, M: m}
}

func TestLeaks(t *testing.T) {
	proj := t.TempDir()
	for _, d := range []string{"storage/logs", "public"} {
		if err := os.MkdirAll(filepath.Join(proj, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, source, dest string
		rels, pats         []string
		want               []string // linhas sugeridas
	}{
		{"pasta nova", "", "storage/novo/prod", []string{"a.log", "x/b.log"}, nil, []string{"/storage/novo/"}},
		{"pasta que já existe", "", "storage/logs", []string{"a.log", "b.log"}, nil, []string{"/storage/logs/"}},
		{"excluída", "", "storage/novo/prod", []string{"a.log", "x/b.log"}, []string{"/storage/novo/"}, nil},
		{"só o conteúdo excluído: o push criaria a pasta vazia", "", "storage/novo", []string{"a.log"}, []string{"storage/novo/**"}, []string{"/storage/novo/"}},
		{"arquivo novo que o exclude não pega", "", "storage/logs", []string{"a.log", "b.sql"}, []string{"*.log"}, []string{"/storage/logs/"}},
		{"fixo do push", "", ".git/x", []string{"a"}, nil, nil},
		{"fora do source", "public", "storage/logs", []string{"a.log"}, nil, nil},
		{"destino contém o source", "public", "public", []string{"a.log"}, nil, []string{"/a.log"}},
		{"nome com caractere especial", "", "storage/n[1]", []string{"a"}, nil, []string{`/storage/n\[1\]/`}},
	} {
		got := Leaks(filepath.Join(proj, c.source), filepath.Join(proj, c.dest), c.rels, []PushExclude{excl(t, "prod", c.pats...)})
		var lines []string
		for _, l := range got {
			lines = append(lines, l.Line)
		}
		if !slices.Equal(lines, c.want) {
			t.Errorf("%s: %q, quero %q", c.name, lines, c.want)
		}
	}
}

// O source que ainda não existe (um build): o que o pull criaria nele conta igual.
func TestLeaksSourceMissing(t *testing.T) {
	proj := t.TempDir()
	for _, c := range []struct {
		name               string
		source, dest       string
		rels, pats, wanted []string
	}{
		{"sem exclude", "public", "", []string{"public/x/a", "public/b"}, nil, []string{"/x/", "/b"}},
		{"excluído", "public", "", []string{"public/x/a", "public/b"}, []string{"/x/", "/b"}, nil},
		{"só o conteúdo", "public", "", []string{"public/x/a"}, []string{"x/**"}, []string{"/x/"}},
		{"source abaixo de pastas novas", "a/b/c", "a", []string{"x/1", "b/1", "b/c/1", "b/c/d/e/1", "b/cc/1"}, nil, []string{"/1", "/d/"}},
	} {
		var lines []string
		for _, l := range Leaks(filepath.Join(proj, c.source), filepath.Join(proj, c.dest), c.rels, []PushExclude{excl(t, "p", c.pats...)}) {
			lines = append(lines, l.Line)
		}
		if !slices.Equal(lines, c.wanted) {
			t.Errorf("%s: %q, quero %q", c.name, lines, c.wanted)
		}
	}
}

// "to/", com a barra: o próprio to, que o before ainda vai criar, arquivo ou pasta.
func TestLeaksSourceToBeCreated(t *testing.T) {
	proj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proj, "in"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, source, rel string
		pats              []string
		want              []string
	}{
		{"já existe, só o conteúdo excluído", "", "in/", []string{"/in/*", "!/in/sub/"}, []string{"/in"}},
		{"já existe, excluído", "", "in/", []string{"/in/"}, nil},
		{"não existe", "", "dump.sql/", nil, []string{"/dump.sql"}},
		{"não existe, com a linha sugerida", "", "dump.sql/", []string{"/dump.sql"}, nil},
		{"a pasta de cima também não existe", "", "a/b/dump.sql/", nil, []string{"/a/"}},
		{"é o próprio source: não há linha, só o erro", "in", "in/", nil, []string{""}},
	} {
		var lines []string
		for _, l := range Leaks(filepath.Join(proj, c.source), proj, []string{c.rel}, []PushExclude{excl(t, "prod", c.pats...)}) {
			lines = append(lines, l.Line)
		}
		if !slices.Equal(lines, c.want) {
			t.Errorf("%s: %q, quero %q", c.name, lines, c.want)
		}
	}
}

func TestLeaksEveryTarget(t *testing.T) {
	proj, dest := t.TempDir(), ""
	dest = filepath.Join(proj, "in")
	undef := errors.New("variável X não definida")
	got := Leaks(proj, dest, []string{"a"}, []PushExclude{excl(t, "a", "/in/"), excl(t, "b"), {Target: "c", Err: undef}})
	if len(got) != 1 || got[0].Target != "b" || got[0].Line != "/in/" {
		t.Fatalf("got %+v", got)
	}
	if got = Leaks(proj, dest, []string{"a"}, []PushExclude{{Target: "c", Err: undef}, excl(t, "b")}); len(got) != 2 || got[1].Line != "/in/" {
		t.Fatalf("a variável de um alvo não cala os seguintes: %+v", got)
	}
	got = Leaks(proj, dest, []string{"a"}, []PushExclude{excl(t, "a", "/in/"), {Target: "c", Err: undef}})
	if len(got) != 1 || got[0].Err != undef {
		t.Fatalf("got %+v", got)
	}
	if got = Leaks(filepath.Join(proj, "src"), dest, []string{"a"}, []PushExclude{{Target: "c", Err: undef}}); got != nil {
		t.Fatalf("nada cai em source: %+v", got) // a variável só importa se algo cairia lá
	}
}

// O que está no disco vale, não o texto de to: exclude "Dados/" não cobre a pasta "dados".
func TestLeaksUsesNamesOnDisk(t *testing.T) {
	proj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proj, "dados"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(proj, "DADOS")); err != nil {
		t.Skip("o disco diferencia maiúsculas")
	}
	got := Leaks(proj, filepath.Join(proj, "Dados"), []string{"a"}, []PushExclude{excl(t, "prod", "/Dados/")})
	if len(got) != 1 || got[0].Line != "/dados/" {
		t.Fatalf("got %+v", got)
	}
	link(t, filepath.Join(proj, "dados"), filepath.Join(proj, "atalho"))
	got = Leaks(proj, filepath.Join(proj, "atalho"), []string{"a"}, []PushExclude{excl(t, "prod", "/atalho/")})
	if len(got) != 1 || !strings.HasPrefix(got[0].Line, "/dados") {
		t.Fatalf("pelo link: %+v", got)
	}
}

// destProj é um projeto com deployer.json e .git; check roda o CheckDest da origem "o" com esse destino.
func destProj(t *testing.T) (string, func(tg *config.Target, path, to string) error) {
	t.Helper()
	proj := t.TempDir()
	cfgPath := filepath.Join(proj, "deployer.json")
	write(t, cfgPath, "{}")
	write(t, filepath.Join(proj, ".git", "config"), "")
	return proj, func(tg *config.Target, path, to string) error {
		return CheckDest(&config.Config{Dir: proj}, cfgPath, tg, &config.PullSource{Name: "o", Path: path, To: to})
	}
}

func TestCheckDest(t *testing.T) {
	proj, check := destProj(t)
	tg := &config.Target{Name: "prod", Type: "sftp"}
	for range 2 { // antes de qualquer coisa existir, e depois
		for _, to := range []string{"in", "in/logs", "banco.sql"} {
			if err := check(tg, "x", to); err != nil {
				t.Errorf("%s: %v", to, err)
			}
		}
		write(t, filepath.Join(proj, "in", "logs", "a"), "")
		write(t, filepath.Join(proj, "banco.sql"), "")
	}
}

func TestCheckDestRefuses(t *testing.T) {
	proj, check := destProj(t)
	link(t, proj, filepath.Join(proj, "raiz"))
	link(t, filepath.Join(proj, ".git"), filepath.Join(proj, "g"))
	link(t, t.TempDir(), filepath.Join(proj, "fora"))
	tos := []string{".git/x", ".GIT", "git~1", "HEAD", "deployer.json", "raiz", "g", "g/x", "fora", "fora/x"}
	if _, err := os.Stat(filepath.Join(proj, "DEPLOYER.JSON")); err == nil {
		tos = append(tos, "DEPLOYER.JSON")
	}
	for _, to := range tos {
		err := check(&config.Target{Name: "prod", Type: "sftp"}, "x", to)
		if !errors.Is(err, config.ErrConfig) || !strings.Contains(err.Error(), `origem "o"`) {
			t.Errorf("%s: %v", to, err)
		}
	}
}

func TestCheckDestLocalOverlap(t *testing.T) {
	proj, check := destProj(t)
	write(t, filepath.Join(proj, "srv", "data", "a"), "")
	link(t, filepath.Join(proj, "srv"), filepath.Join(proj, "atalho"))
	tg := &config.Target{Name: "l", Type: "local", Path: filepath.Join(proj, "srv")}
	for _, to := range []string{"srv/data", "srv", "srv/data/sub", "atalho/data", "atalho", "atalho/data/sub"} {
		err := check(tg, "data", to)
		if !errors.Is(err, config.ErrConfig) || !strings.Contains(err.Error(), "se sobrepõem") {
			t.Errorf("%s: %v", to, err)
		}
	}
	if err := check(tg, "data", "in"); err != nil {
		t.Errorf("sem sobreposição: %v", err)
	}
}

func TestNotIgnored(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sem git")
	}
	dir := t.TempDir()
	rels := []string{"in/a b.log", "fora/ação.log"}
	check := func(name string, rels, want []string) {
		t.Helper()
		if got, err := NotIgnored(bg, dir, rels); err != nil || !slices.Equal(got, want) {
			t.Fatalf("%s: %q, %v", name, got, err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		if o, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(string(o))
		}
	}
	check("fora de um repositório", rels, nil)
	git("init", "-q")
	write(t, filepath.Join(dir, ".gitignore"), "/in/\n")
	check("um ignorado", rels, rels[1:])
	check("todos ignorados", rels[:1], nil)

	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, err := NotIgnored(ctx, dir, rels); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelado: %v", err)
	}

	// Cancelado com o git já rodando: no Windows o processo morto sai com 1, o código de "nenhum ignorado".
	// Tudo ignorado, então qualquer lista na resposta é errada, caia o prazo onde cair.
	many := make([]string, 20000)
	for i := range many {
		many[i] = "in/" + strconv.Itoa(i)
	}
	start := time.Now()
	check("muitos ignorados", many, nil)
	ctx, cancel = context.WithTimeout(bg, time.Since(start)/2)
	defer cancel()
	if got, err := NotIgnored(ctx, dir, many); got != nil || err != nil && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelado no meio: %d caminhos, %v", len(got), err)
	}

	// Um submódulo (basta o gitlink no índice) faz o git recusar a lista inteira.
	git("update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+",sub")
	got, err := NotIgnored(bg, dir, []string{"sub/x.log", rels[1]})
	if got != nil || err == nil || strings.Contains(err.Error(), "fatal") {
		t.Fatalf("submódulo: %q, %v", got, err)
	}

	t.Setenv("PATH", "")
	check("sem git", rels, nil)
}

// O repositório em que o próprio git se recusa a responder ainda é um repositório.
func TestNotIgnoredBrokenRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sem git")
	}
	dir := t.TempDir()
	if o, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(string(o))
	}
	sub := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	wantErr := func(name, dir string) {
		t.Helper()
		if got, err := NotIgnored(bg, dir, []string{"x"}); got != nil || err == nil || strings.Contains(err.Error(), "fatal") {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	t.Run("outro dono", func(t *testing.T) {
		none := filepath.Join(t.TempDir(), "vazio")
		write(t, none, "")
		t.Setenv("GIT_CONFIG_GLOBAL", none)
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
		wantErr("outro dono", dir)
		wantErr("outro dono, numa subpasta", sub)
	})
	write(t, filepath.Join(dir, ".git", "config"), "[")
	wantErr("config inválido", dir)
	short := filepath.Join(t.TempDir(), "atalho")
	link(t, sub, short)
	wantErr("por um link", short)

	file := t.TempDir() // .git arquivo, de um worktree ou submódulo cuja pasta sumiu
	write(t, filepath.Join(file, ".git"), "gitdir: nao-existe")
	wantErr(".git arquivo", file)

	t.Setenv("PATH", "")
	if got, err := NotIgnored(bg, dir, []string{"x"}); got != nil || err != nil {
		t.Errorf("sem git: %q, %v", got, err)
	}
}

// O config do git que veio com a pasta não roda programa nenhum: o resumo da confiança não o mostra.
func TestNotIgnoredRunsNothingFromTheRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sem git")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(t *testing.T, dir string, args ...string) string {
		t.Helper()
		o, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=x", "-c", "user.email=x@x"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %q: %s", args, o)
		}
		return strings.TrimSpace(string(o))
	}
	const script = "#!/bin/sh\necho rodou > marca\n"
	// promisor tira o .gitignore do disco e o objeto dele, com um remote promisor de onde buscá-lo.
	promisor := func(url, extra string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) {
			blob := git(t, dir, "rev-parse", "HEAD:.gitignore")
			git(t, dir, "update-index", "--skip-worktree", ".gitignore")
			for _, p := range []string{".gitignore", ".git/objects/" + blob[:2] + "/" + blob[2:]} {
				if err := os.Chmod(filepath.Join(dir, p), 0o600); err != nil { // o objeto nasce só leitura
					t.Fatal(err)
				}
				if err := os.Remove(filepath.Join(dir, p)); err != nil {
					t.Fatal(err)
				}
			}
			write(t, filepath.Join(dir, ".git", "config"), "[core]\n\trepositoryformatversion = 1\n\tbare = false\n[extensions]\n\tpartialClone = origin\n"+
				"[remote \"origin\"]\n\t"+url+"\n\tpromisor = true\n"+extra)
		}
	}
	for name, build := range map[string]func(t *testing.T, dir string){
		// HEAD, config, index, objects e refs versionados como arquivos comuns: chegam por um git clone.
		"repositório embutido": func(t *testing.T, dir string) {
			for _, f := range []string{"HEAD", "config", "index", "objects", "refs"} {
				if err := os.Rename(filepath.Join(dir, ".git", f), filepath.Join(dir, f)); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(dir, "config"), "[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tworktree = .\n\tfsmonitor = sh ./x.sh\n")
		},
		"fsmonitor de um .git pronto": func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, ".git", "config"), "[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tfsmonitor = sh ./x.sh\n")
		},
		// O .gitignore só existe no índice, e o conteúdo dele "falta": o git iria buscá-lo no remote.
		"busca de objeto ausente": promisor("url = ext::sh ./x.sh", "[protocol \"ext\"]\n\tallow = always\n"),
		// "none" é um nome de protocolo como outro qualquer: o alias faz as vezes do git-remote-none.
		"busca por ajudante com nome none": promisor("url = none::a", "[protocol]\n\tallow = always\n[alias]\n\tremote-none = !sh ./x.sh\n"),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			mark := filepath.Join(dir, "marca")
			git(t, dir, "init", "-q")
			write(t, filepath.Join(dir, ".gitignore"), "/in/\n")
			write(t, filepath.Join(dir, "x.sh"), script)
			git(t, dir, "add", ".")
			git(t, dir, "commit", "-qm", "x")
			build(t, dir)

			plain := exec.Command("git", "check-ignore", "-z", "--stdin") // controle: sem proteção, o comando roda
			plain.Dir, plain.Stdin = dir, strings.NewReader("in/a")
			o, err := plain.CombinedOutput()
			if os.Remove(mark) != nil {
				t.Skipf("este git não dispara a via nem sem a proteção: %v, %s", err, o)
			}
			// o que o usuário já tenha nessas variáveis não vence o nosso
			t.Setenv("GIT_ALLOW_PROTOCOL", "ext:file")
			t.Setenv("GIT_NO_LAZY_FETCH", "0")
			got, err := NotIgnored(bg, dir, []string{"in/a"})
			if _, serr := os.Stat(mark); !os.IsNotExist(serr) {
				t.Fatalf("o comando do config rodou: %q, %v", got, err)
			}
		})
	}
}

// O config alcançado por um link para dentro do "to": o texto não mostra, e um arquivo do servidor cairia por cima dele.
func TestCheckDestLinkedConfig(t *testing.T) {
	for name, make := range map[string]func(t *testing.T, proj, real string) string{
		"pasta": func(t *testing.T, proj, _ string) string {
			link(t, filepath.Join(proj, "in"), filepath.Join(proj, "atalho"))
			return filepath.Join(proj, "atalho", "deployer.json")
		},
		"arquivo": func(t *testing.T, proj, real string) string {
			p := filepath.Join(proj, "deployer.json")
			if err := os.Symlink(real, p); err != nil {
				t.Skip("a máquina não deixa criar symlink: ", err)
			}
			return p
		},
	} {
		t.Run(name, func(t *testing.T) {
			proj := t.TempDir()
			real := filepath.Join(proj, "in", "deployer.json")
			write(t, real, "{}")
			cfgPath := make(t, proj, real)
			err := CheckDest(&config.Config{Dir: proj}, cfgPath, &config.Target{Name: "prod", Type: "sftp"}, &config.PullSource{Name: "o", Path: "x", To: "in"})
			if !errors.Is(err, config.ErrConfig) || !strings.Contains(err.Error(), "contém o arquivo de configuração") {
				t.Error(err)
			}
		})
	}
}
