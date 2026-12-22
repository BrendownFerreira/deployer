// Package release publica em releases/<id> com link simbólico current, num servidor com shell POSIX
// (GNU coreutils). O conteúdo chega antes, espelhado em <base>/source; cada release é uma cópia dele.
package release

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/hooks"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// SourceDir é a pasta, dentro de path, que recebe o envio incremental.
const SourceDir = "source"

const (
	logFile      = "deploys.log"
	failedSuffix = ".falhou"
	undoneSuffix = ".revertida"
	initial      = "inicial" // pasta que já era o site antes da primeira release
)

var idRe = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}$`)

// ID é o nome da release: data e hora UTC; a ordem por nome decide a poda e a volta.
func ID(t time.Time) string { return t.UTC().Format("20060102-150405") }

// Server roda os passos de release em base.
type Server struct {
	Run  transport.Runner
	Base string // path do alvo, como está no config
	Opt  config.Releases
	Out  io.Writer // avisos
}

func q(s string) string { return hooks.Quote(s) }

// sh roda script com set -e dentro de base e devolve o stdout; o stderr entra no erro.
func (s *Server) sh(ctx context.Context, script string) (string, error) {
	var out, errb bytes.Buffer
	code, err := s.Run.Run(ctx, "set -e; cd "+q(s.Base)+"; "+script, &out, &errb)
	if err == nil && code != 0 {
		err = fmt.Errorf("saída %d: %s", code, strings.TrimSpace(errb.String()))
	}
	return out.String(), err
}

// Prepare cria releases/ e as pastas compartilhadas.
func (s *Server) Prepare(ctx context.Context) error {
	script := "mkdir -p releases " + SourceDir + " shared"
	for _, d := range s.Opt.Dirs {
		script += "; mkdir -p " + q(path.Join("shared", d))
	}
	_, err := s.sh(ctx, script)
	return err
}

// Exists diz se releases/<id> já está lá.
func (s *Server) Exists(ctx context.Context, id string) (bool, error) {
	out, err := s.sh(ctx, "if [ -e releases/"+id+" ]; then echo 1; fi")
	return strings.TrimSpace(out) == "1", err
}

// Current devolve a release ativa ("" = nenhuma).
func (s *Server) Current(ctx context.Context) (string, error) {
	out, err := s.sh(ctx, "readlink current 2>/dev/null || true")
	if out = strings.TrimSpace(out); out == "" {
		return "", err
	}
	return path.Base(out), err
}

func (s *Server) list(ctx context.Context) ([]string, error) {
	out, err := s.sh(ctx, "ls -1 releases 2>/dev/null || true")
	return strings.Fields(out), err
}

// logged devolve id -> revisão das releases que terminaram um deploy (linha no deploys.log).
func (s *Server) logged(ctx context.Context) (map[string]string, error) {
	out, err := s.sh(ctx, "cat "+logFile+" 2>/dev/null || true")
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) == 4 && f[3] == "deploy" {
			m[f[0]] = f[1]
		}
	}
	return m, err
}

func (s *Server) log(ctx context.Context, id, rev, kind string, now time.Time) error {
	_, err := s.sh(ctx, "printf '%s %s %s %s\\n' "+q(id)+" "+q(rev)+" "+q(now.UTC().Format(time.RFC3339))+" "+q(kind)+" >> "+logFile)
	return err
}

// Create monta releases/<id> a partir de source: cópia, arquivo de revisão e links para shared.
func (s *Server) Create(ctx context.Context, id string) error {
	if !idRe.MatchString(id) {
		return fmt.Errorf("release inválida: %q", id)
	}
	rel := "releases/" + id
	script := "mkdir -p releases; [ ! -e " + rel + " ] || { echo 'a release " + id + " já existe' >&2; exit 1; }; cp -a " + SourceDir + " " + rel
	if f := s.Opt.RevisionFile; f != "" {
		script += "; printf '%s\\n' " + id + " > " + q(rel+"/"+f)
	}
	for _, p := range s.Opt.Shared {
		up := strings.Repeat("../", strings.Count(p, "/")+2) // releases/<id>/<p> -> base
		script += "; [ -e " + q("shared/"+p) + " ] || { echo " + q("falta shared/"+p+"; rode o setup") + " >&2; exit 1; }" +
			"; rm -rf " + q(rel+"/"+p) + "; mkdir -p " + q(path.Dir(rel+"/"+p)) + "; ln -s " + q(up+"shared/"+p) + " " + q(rel+"/"+p)
	}
	_, err := s.sh(ctx, script)
	return err
}

// Dir é a pasta da release no servidor (para os hooks).
func (s *Server) Dir(id string) string { return path.Join(s.Base, "releases", id) }

// Fail renomeia uma release que não chegou a ser ativada.
func (s *Server) Fail(ctx context.Context, id string) error {
	_, err := s.sh(ctx, fmt.Sprintf("cur=$(readlink current 2>/dev/null || true); if [ -d releases/%[1]s ] && [ \"${cur##*/}\" != %[1]s ]; then rm -rf releases/%[1]s%[2]s; mv releases/%[1]s releases/%[1]s%[2]s; fi", id, failedSuffix))
	return err
}

// swap troca o link link -> target de forma atômica (rename sobre o link antigo).
func swap(target, link string) string {
	return "ln -sfn " + q(target) + " " + q(link+".new") + " && mv -Tf " + q(link+".new") + " " + q(link)
}

// Activate aponta current (e os links) para a release. Se um link falhar depois do current trocado,
// current volta ao que era.
func (s *Server) Activate(ctx context.Context, id string) error {
	script := "[ -d releases/" + id + " ] || { echo 'release inexistente: " + id + "' >&2; exit 1; }; prev=$(readlink current 2>/dev/null || true); " +
		swap("releases/"+id, "current")
	if len(s.Opt.Links) > 0 {
		var steps []string
		for _, name := range sortedKeys(s.Opt.Links) {
			// pasta de verdade no lugar do link (a da hospedagem) é guardada, nunca apagada
			steps = append(steps, fmt.Sprintf("{ if [ -d %[1]s ] && [ ! -L %[1]s ]; then [ ! -e %[2]s ] && mv -T %[1]s %[2]s; fi; }", q(name), q(name+".antes-"+id)),
				swap(s.Opt.Links[name], name))
		}
		script += "; if ! { " + strings.Join(steps, " && ") + "; }; then if [ -n \"$prev\" ]; then " + swap2("$prev", "current") +
			"; else rm -f current; fi; echo 'falha ao trocar os links; current restaurado' >&2; exit 1; fi"
	}
	_, err := s.sh(ctx, script)
	return err
}

// swap2 é swap com o alvo numa variável do shell.
func swap2(variable, link string) string {
	return "ln -sfn \"" + variable + "\" " + q(link+".new") + " && mv -Tf " + q(link+".new") + " " + q(link)
}

func sortedKeys(m map[string]string) []string {
	k := make([]string, 0, len(m))
	for n := range m {
		k = append(k, n)
	}
	slices.Sort(k)
	return k
}

// LogDeploy torna a release alvo de volta.
func (s *Server) LogDeploy(ctx context.Context, id, rev string, now time.Time) error {
	return s.log(ctx, id, rev, "deploy", now)
}

// Prune apaga releases falhas, revertidas, interrompidas (sem linha no log) e as mais velhas que Keep.
// A ativa nunca sai.
func (s *Server) Prune(ctx context.Context) error {
	all, err := s.list(ctx)
	if err != nil {
		return err
	}
	logged, err := s.logged(ctx)
	if err != nil {
		return err
	}
	cur, err := s.Current(ctx)
	if err != nil {
		return err
	}
	var dead, ok []string
	for _, d := range all {
		base := strings.TrimSuffix(strings.TrimSuffix(d, failedSuffix), undoneSuffix)
		switch {
		case !idRe.MatchString(base):
		case base != d:
			dead = append(dead, d)
		case d == cur:
			ok = append(ok, d)
		case logged[d] == "":
			dead = append(dead, d)
		default:
			ok = append(ok, d)
		}
	}
	slices.Sort(ok)
	if n := len(ok) - s.Opt.Keep; n > 0 {
		for _, d := range ok[:n] {
			if d != cur {
				dead = append(dead, d)
			}
		}
	}
	if len(dead) == 0 {
		return nil
	}
	script := "rm -rf"
	for _, d := range dead {
		script += " " + q("releases/"+d)
	}
	_, err = s.sh(ctx, script)
	return err
}

// ErrNoPrevious: não há release para onde voltar.
var ErrNoPrevious = errors.New("nenhuma release anterior para voltar")

// Previous devolve a ativa e o alvo da volta (a maior release menor que a ativa que terminou um deploy).
func (s *Server) Previous(ctx context.Context) (cur, prev string, err error) {
	if cur, err = s.Current(ctx); err != nil {
		return "", "", err
	}
	if cur == "" || cur == initial {
		return cur, "", ErrNoPrevious
	}
	all, err := s.list(ctx)
	if err != nil {
		return cur, "", err
	}
	logged, err := s.logged(ctx)
	if err != nil {
		return cur, "", err
	}
	hasInitial := false
	for _, d := range all {
		hasInitial = hasInitial || d == initial
		if idRe.MatchString(d) && d < cur && d > prev && logged[d] != "" {
			prev = d
		}
	}
	if prev == "" && hasInitial {
		prev = initial
	}
	if prev == "" {
		return cur, "", ErrNoPrevious
	}
	return cur, prev, nil
}

// Revert ativa prev, marca cur como revertida e registra a volta.
func (s *Server) Revert(ctx context.Context, cur, prev string, now time.Time) error {
	logged, err := s.logged(ctx)
	if err != nil {
		return err
	}
	if err := s.Activate(ctx, prev); err != nil {
		return err
	}
	if _, err := s.sh(ctx, fmt.Sprintf("rm -rf releases/%[1]s%[2]s; mv releases/%[1]s releases/%[1]s%[2]s", cur, undoneSuffix)); err != nil {
		return err
	}
	rev := logged[prev]
	if rev == "" {
		rev = "-"
	}
	return s.log(ctx, prev, rev, "rollback", now)
}

// Status é o texto do comando status.
func (s *Server) Status(ctx context.Context) (string, error) {
	return s.sh(ctx, "echo \"current: $(readlink current 2>/dev/null || echo '(nenhum)')\"; echo releases:; ls -1 releases 2>/dev/null | sed 's/^/  /'; echo 'deploys.log (últimas 5):'; tail -n 5 "+logFile+" 2>/dev/null || true")
}

// ReadShared devolve shared/<name>; exists=false quando não há.
func (s *Server) ReadShared(ctx context.Context, name string) (data []byte, exists bool, err error) {
	p := q("shared/" + name)
	out, err := s.sh(ctx, "if [ -f "+p+" ]; then echo 1; cat "+p+"; else echo 0; fi")
	if err != nil {
		return nil, false, err
	}
	flag, rest, _ := strings.Cut(out, "\n")
	if flag != "1" {
		return nil, false, nil
	}
	return []byte(rest), true, nil
}

// BackupShared copia shared/<name> para shared/<name>.bak-<id> (se existir).
func (s *Server) BackupShared(ctx context.Context, name, id string) error {
	p := "shared/" + name
	_, err := s.sh(ctx, "if [ -f "+q(p)+" ]; then cp -p "+q(p)+" "+q(p+".bak-"+id)+"; fi")
	return err
}
