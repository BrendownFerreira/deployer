package pull

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/match"
	"github.com/BrendownFerreira/deployer/internal/paths"
)

func badDest(tg *config.Target, src *config.PullSource, why string) error {
	return fmt.Errorf("%w: alvo %q: origem %q: destino %q: %s", config.ErrConfig, tg.Name, src.Name, src.To, why)
}

const (
	isConfig  = "é o próprio arquivo de configuração"
	hasConfig = "contém o arquivo de configuração"
)

// CheckTo confere o destino só pelo texto: não segue link, e por isso o validate o usa sem confiança.
func CheckTo(cfg *config.Config, cfgPath string, tg *config.Target, src *config.PullSource) error {
	if why := Refuse(src.To); why != "" {
		return badDest(tg, src, why)
	}
	to := filepath.Join(cfg.Dir, filepath.FromSlash(src.To))
	abs, err := filepath.Abs(cfgPath)
	if err == nil && (to == abs || runtime.GOOS == "windows" && strings.EqualFold(to, abs)) {
		return badDest(tg, src, isConfig)
	}
	// um projeto acima da pasta do config pode ter um to que o contém: um arquivo do servidor cairia por cima dele
	if rel, e := filepath.Rel(to, abs); err == nil && e == nil && filepath.IsLocal(rel) {
		return badDest(tg, src, hasConfig)
	}
	return nil
}

// CheckDest confere, no caminho real, o destino de uma origem. Segue links: só depois da confiança.
func CheckDest(cfg *config.Config, cfgPath string, tg *config.Target, src *config.PullSource) error {
	bad := func(why string) error { return badDest(tg, src, why) }
	if err := CheckTo(cfg, cfgPath, tg, src); err != nil {
		return err
	}
	real := paths.Real(filepath.Join(cfg.Dir, filepath.FromSlash(src.To)))
	if _, ok := paths.Under(real, cfg.Dir); ok {
		return bad("é a pasta do projeto, ou a contém")
	}
	rel, ok := paths.Under(cfg.Dir, real)
	if !ok {
		return bad("sai da pasta do projeto")
	}
	if why := Refuse(filepath.ToSlash(rel)); why != "" { // .git alcançado por link ou nome curto
		return bad(why)
	}
	if abs, err := filepath.Abs(cfgPath); err == nil { // a pasta do nome e a do arquivo, se ele é um link
		_, named := paths.Under(real, filepath.Dir(abs))
		if at, ok := paths.Under(real, abs); named || ok && at != "" && at != "." {
			return bad(hasConfig)
		}
	}
	if fi, err := os.Stat(real); err == nil {
		if ci, err := os.Stat(cfgPath); err == nil && os.SameFile(fi, ci) {
			return bad(isConfig)
		}
	}
	if tg.Type == "local" {
		from := filepath.Join(tg.Path, filepath.FromSlash(src.Path))
		_, in := paths.Under(from, real)
		_, over := paths.Under(real, from)
		if in || over { // sem os caminhos: o do alvo pode vir de ${VAR}
			return bad("a origem e o destino se sobrepõem (um contém o outro)")
		}
	}
	return nil
}

// NotIgnored devolve os caminhos de rels (relativos a dir) que o git não ignora.
// Sem git instalado, ou sem .git de dir para cima, é nil, nil; fora isso, falha do git é erro.
func NotIgnored(ctx context.Context, dir string, rels []string) ([]string, error) {
	// O config do git pode ter vindo com a pasta, e o resumo da confiança não mostra o que ele rodaria: aqui não roda.
	cmd := exec.CommandContext(ctx, "git", "-c", "core.fsmonitor=false", "-c", "safe.bareRepository=explicit", "check-ignore", "-z", "--stdin")
	// git antigo ignora GIT_NO_LAZY_FETCH e busca mesmo assim: aí GIT_ALLOW_PROTOCOL só libera um nome sorteado,
	// porque um fixo ("none" também) o config hostil usa em url = none::x com um alias remote-none.
	// No fim da lista, as duas vencem o que o usuário já tenha.
	cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL="+rand.Text())
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(strings.Join(rels, "\x00"))
	out, err := cmd.Output()
	if ctx.Err() != nil { // no Windows o git morto pelo cancelamento sai com 1, como "nenhum ignorado"
		return nil, ctx.Err()
	}
	if ee := (*exec.ExitError)(nil); err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) { // 1: nenhum ignorado
		if errors.Is(err, exec.ErrNotFound) || !inRepo(dir) {
			return nil, nil
		}
		return nil, errors.New("o git não respondeu ao check-ignore")
	}
	ignored := map[string]bool{}
	for _, r := range strings.Split(string(out), "\x00") {
		ignored[r] = true
	}
	var left []string
	for _, r := range rels {
		if !ignored[r] {
			left = append(left, r)
		}
	}
	return left, nil
}

// inRepo procura o .git, pasta ou arquivo, de dir para cima. Não pergunta ao git: com outro dono ou config
// inválido, ele falha como se não houvesse repositório.
func inRepo(dir string) bool {
	for d := paths.Real(dir); ; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return true
		}
		if filepath.Dir(d) == d {
			return false
		}
	}
}

// PushExclude é o que o push de um alvo deixa de fora: só o exclude escrito no config e os fixos.
type PushExclude struct {
	Target string
	M      *match.Matcher
	Err    error // variável não definida no exclude: não dá para conferir
}

// Leak é uma linha de exclude que falta para o que veio do servidor não voltar no próximo push.
type Leak struct {
	Target string // o primeiro alvo que enviaria
	Line   string
	Err    error // do PushExclude, ou errDestIsSource (sem Target)
}

var errDestIsSource = errors.New("to é a própria pasta source e a origem ainda não existe: use uma subpasta excluída do push")

// Leaks confere cada arquivo de rels (relativos a dest, absoluto) e cada pasta que o pull criaria para ele
// dentro de source. Compara os nomes como estão no disco: o exclude diferencia maiúsculas, o disco às vezes não.
// Um rel com "/" no fim é o próprio destino de uma origem que o before ainda vai criar.
func Leaks(source, dest string, rels []string, targets []PushExclude) []Leak {
	type dir struct {
		rel string // em source; "." é a própria
		in  bool
		new string // a pasta mais alta que o pull criaria, em source; "" = nenhuma
		// absent: não existe, e então nada abaixo dela existe: o resto sai por texto, sem ir ao disco.
		absent bool
		source string // com absent e fora de source: onde source, que também não existe, fica abaixo dela; "" = não fica
	}
	_, err := os.Stat(source)
	noSource := err != nil
	underSource := paths.Within(source) // uma vez só, e não a cada pasta
	seen := map[string]dir{}
	var look func(abs string) dir
	look = func(abs string) dir {
		if d, ok := seen[abs]; ok {
			return d
		}
		var d dir
		parent, name := filepath.Dir(abs), filepath.Base(abs)
		up := seen[parent]
		if d.absent = up.absent; !d.absent {
			_, err := os.Lstat(abs)
			if d.absent = errors.Is(err, fs.ErrNotExist); d.absent && parent != abs {
				up = look(parent)
			}
		}
		switch {
		case up.absent && up.in:
			d.rel, d.in = path.Join(up.rel, name), true
		case up.absent && up.source != "":
			r, err := filepath.Rel(name, up.source)
			if d.in = err == nil && r == "."; d.in {
				d.rel = "."
			} else if err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
				d.source = r
			}
		case up.absent:
		default:
			if rel, ok := underSource(abs); ok {
				d.rel, d.in = path.Clean(filepath.ToSlash(rel)), true // Clean: "" vira "."
			} else if d.absent && noSource {
				d.source, _ = paths.Under(abs, source)
			}
		}
		if d.in && d.absent {
			if d.new = d.rel; up.new != "" && up.new != "." {
				d.new = up.new
			}
		}
		seen[abs] = d
		return d
	}
	var out []Leak
	have := map[Leak]bool{}
	add := func(l Leak) {
		if !have[l] {
			have[l] = true
			out = append(out, l)
		}
	}
	for _, r := range rels {
		at, own := filepath.Join(dest, filepath.FromSlash(r)), strings.HasSuffix(r, "/")
		if !own {
			at = filepath.Dir(at)
		}
		d := look(at)
		if !d.in {
			continue
		}
		if own && d.rel == "." { // o próprio source não se exclui: parar aqui, antes que o before crie algo no servidor
			add(Leak{Err: errDestIsSource})
			continue
		}
		file := path.Join(d.rel, path.Base(r))
		for _, t := range targets {
			if t.Err != nil {
				add(Leak{t.Target, "", t.Err})
				continue
			}
			if own && (d.new == "" || d.new == d.rel) { // arquivo ou pasta, não se sabe: a linha sai sem "/" e cobre os dois
				if !t.M.Excluded(d.rel, true) {
					add(Leak{t.Target, match.Literal(d.rel), nil})
					break
				}
				continue
			}
			if d.new != "" && d.new != "." && !t.M.Excluded(d.new, true) {
				add(Leak{t.Target, match.Literal(d.new) + "/", nil})
				break
			}
			if !t.M.Excluded(file, false) {
				line := match.Literal(file)
				if d.rel != "." {
					line = match.Literal(d.rel) + "/"
				}
				add(Leak{t.Target, line, nil})
				break
			}
		}
	}
	return out
}
