package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/hooks"
	"github.com/BrendownFerreira/deployer/internal/manifest"
	"github.com/BrendownFerreira/deployer/internal/plan"
	"github.com/BrendownFerreira/deployer/internal/trust"
	"github.com/BrendownFerreira/deployer/internal/update"
)

// report é o objeto JSON único de --json (design §7.7, "format": 1). Error só aparece quando o comando falha.
type report struct {
	Format   int          `json:"format"`
	Command  string       `json:"command"`
	Target   string       `json:"target"`
	Project  string       `json:"project,omitempty"` // só no pull com projects
	Plan     any          `json:"plan"`              // *jsonPlan no plan e no push; *jsonPull no pull
	Result   any          `json:"result"`            // *jsonResult no push; *jsonPullResult no pull
	Warnings []string     `json:"warnings"`
	Update   *update.Info `json:"update"` // aviso de versão (design §7.8); null quando não há
	Error    string       `json:"error,omitempty"`
	Version  string       `json:"version,omitempty"` // só em version --check

	Projects []jsonProject `json:"projects,omitempty"` // só com projects no config; Plan e Result da raiz ficam null

	label  string          // na frente de cada aviso em modo texto
	warned map[string]bool // os de Warnings: procurar na lista seria quadrático
}

// jsonProject é o envio de um projeto a um alvo.
type jsonProject struct {
	Project  string   `json:"project"`
	Target   string   `json:"target"`
	Status   string   `json:"status"`
	Plan     any      `json:"plan"`
	Result   any      `json:"result"`
	Warnings []string `json:"warnings"`
	Error    string   `json:"error,omitempty"`
}

type jsonChmod struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
}

type jsonPlan struct {
	FirstDeploy          bool        `json:"first_deploy"`
	Mkdir                []string    `json:"mkdir"`
	Upload               []string    `json:"upload"`
	Chmod                []jsonChmod `json:"chmod"`
	Delete               []string    `json:"delete"`
	RemoveDir            []string    `json:"remove_dir"`
	Drift                []string    `json:"drift"`
	Foreign              []string    `json:"foreign"`
	UntrackedOverwritten []string    `json:"untracked_overwritten"`
	Files                []jsonFile  `json:"files"`
	Hooks                jsonHooks   `json:"hooks"`

	Folders  []jsonFolder `json:"folders,omitzero"` // só com projects
	Owner    []jsonOwner  `json:"owner,omitzero"`
	Symlinks []jsonLink   `json:"symlinks,omitzero"`
}

type jsonOwner struct {
	Path  string `json:"path"`
	Owner string `json:"owner"` // "usuario", "usuario:grupo" ou ":grupo", como o config pede
}

type jsonLink struct {
	Path   string `json:"path"`
	To     string `json:"to"`
	Action string `json:"action"`           // as ações de plan.Link
	Backup string `json:"backup,omitempty"` // em "backup": o nome novo do que está no lugar
	Items  *int   `json:"items,omitempty"`  // em "replace" de uma pasta: quantos itens dela serão apagados
}

type jsonFolder struct {
	Path   string `json:"path"`
	Mode   string `json:"mode"`   // como está no config
	Action string `json:"action"` // "create", "chmod" ou "same"
}

type jsonHookList struct {
	Before []string `json:"before"`
	After  []string `json:"after"`
}

// jsonHooks são os comandos crus do alvo (nunca os expandidos); as listas nunca são null.
type jsonHooks struct {
	Local  jsonHookList `json:"local"`
	Remote jsonHookList `json:"remote"`
}

func newJSONHooks(h config.Hooks) jsonHooks {
	l := func(x config.HookList) jsonHookList { return jsonHookList{nz(x.Before), nz(x.After)} }
	return jsonHooks{l(h.Local), l(h.Remote)}
}

type jsonFile struct {
	Path   string `json:"path"`
	Action string `json:"action"` // "upload" ou "same"
}

type jsonFailure struct {
	Path string `json:"path"`
	Op   string `json:"op"`
	Err  string `json:"error"`
}

type jsonResult struct {
	Uploaded []string       `json:"uploaded"`
	Deleted  []string       `json:"deleted"`
	Chmodded []string       `json:"chmodded"`
	Failed   []jsonFailure  `json:"failed"`
	Hooks    []hooks.Result `json:"hooks"`
}

// nz troca nil por lista vazia, para o JSON nunca ter null onde o contrato diz lista.
func nz(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func toJSONPlan(p plan.Plan, files map[string]string) *jsonPlan {
	ch := make([]jsonChmod, 0, len(p.Chmod))
	for _, c := range p.Chmod {
		ch = append(ch, jsonChmod{c.Path, manifest.ModeString(c.Mode)})
	}
	fl := make([]jsonFile, 0, len(files))
	for _, d := range slices.Sorted(maps.Keys(files)) {
		act := "same"
		if slices.Contains(p.Upload, d) {
			act = "upload"
		}
		fl = append(fl, jsonFile{d, act})
	}
	return &jsonPlan{FirstDeploy: p.FirstDeploy, Mkdir: nz(p.Mkdir), Upload: nz(p.Upload), Chmod: ch, Delete: nz(p.Delete), RemoveDir: nz(p.RemoveDir),
		Drift: nz(p.Drift), Foreign: nz(p.Foreign), UntrackedOverwritten: nz(p.UntrackedOverwritten), Files: fl, Hooks: newJSONHooks(config.Hooks{})}
}

func (a *app) writeJSON(r *report) {
	enc := json.NewEncoder(a.out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(r)
}

const listLimit = 20

func (a *app) section(title, mark string, items []string, verbose bool) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(a.out, "%s (%d):\n", title, len(items))
	for i, it := range items {
		if i == listLimit && !verbose {
			fmt.Fprintln(a.out, more(len(items), ""))
			break
		}
		fmt.Fprintf(a.out, "  %s %s\n", mark, esc(it))
	}
}

// more é a linha que fecha uma lista de n itens cortada em listLimit; note vem logo depois da conta.
func more(n int, note string) string {
	return fmt.Sprintf("  ... e mais %d%s (use -v para listar tudo)", n-listLimit, note)
}

// needsRun diz se o push tem algo a rodar mesmo com o plano vazio: hooks remotos e local.after.
// local.before já rodou antes do plano e não conta.
func needsRun(h config.Hooks) bool {
	return len(h.Remote.Before)+len(h.Remote.After)+len(h.Local.After) > 0
}

// printPlan mostra o plano. files: destino -> como mostrá-lo.
func (a *app) printPlan(target string, p plan.Plan, filesKey string, files map[string]string, folders []jsonFolder, hk config.Hooks, verbose bool) {
	first := ""
	if p.FirstDeploy {
		first = " (primeiro deploy)"
	}
	fmt.Fprintf(a.out, "Plano para %s%s: enviar %d, apagar %d, chmod %d, pastas novas %d, pastas a remover %d, divergências %d, estrangeiros %d, sobrescritos não rastreados %d\n",
		esc(target), first, len(p.Upload), len(p.Delete), len(p.Chmod), len(p.Mkdir), len(p.RemoveDir), len(p.Drift), len(p.Foreign), len(p.UntrackedOverwritten))
	a.section("Divergências (alterados no destino, serão sobrescritos)", "!", p.Drift, verbose)
	a.section("Pastas novas", "+", p.Mkdir, verbose)
	a.section("Enviar", "+", p.Upload, verbose)
	own := make([]string, len(p.Chown))
	for i, c := range p.Chown {
		own[i] = c.Path + " → " + c.Owner
	}
	a.section("Dono", "~", own, verbose)
	ch := make([]string, len(p.Chmod))
	for i, c := range p.Chmod {
		ch[i] = fmt.Sprintf("%s %s", manifest.ModeString(c.Mode), c.Path)
	}
	a.section("Permissões (chmod)", "~", ch, verbose)
	a.section("Apagar", "-", p.Delete, verbose)
	a.section("Pastas a remover", "-", p.RemoveDir, verbose)
	a.section("Estrangeiros (no destino, desconhecidos; use --mirror para apagar)", "?", p.Foreign, verbose)
	a.section("Não rastreados que serão sobrescritos", "!", p.UntrackedOverwritten, verbose)
	if len(files) > 0 {
		fmt.Fprintf(a.out, "Arquivos de %s (%d):\n", filesKey, len(files))
		for _, d := range slices.Sorted(maps.Keys(files)) {
			mark := "="
			if slices.Contains(p.Upload, d) {
				mark = "+"
			}
			fmt.Fprintf(a.out, "  %s %s\n", mark, esc(files[d]))
		}
	}
	if len(folders) > 0 {
		fmt.Fprintf(a.out, "Pastas de folders (%d):\n", len(folders))
		for _, f := range folders {
			fmt.Fprintf(a.out, "  %s %s %s\n", map[string]string{"create": "+", "chmod": "~", "same": "="}[f.Action], f.Mode, esc(f.Path))
		}
	}
	if len(p.Links) > 0 {
		fmt.Fprintf(a.out, "Links (%d):\n", len(p.Links))
		for _, l := range p.Links {
			fmt.Fprintln(a.out, "  "+esc(linkShown(l)))
		}
	}
	if !hk.Empty() {
		fmt.Fprintln(a.out, "Comandos:")
		a.printCommands("", hk)
	}
	if p.Empty() && !needsRun(hk) {
		fmt.Fprintln(a.out, "Nada a fazer.")
	}
}

// printCommands lista os comandos crus na ordem em que rodam; prefix já vem por esc.
func (a *app) printCommands(prefix string, hk config.Hooks) {
	for _, g := range []struct {
		label string
		cmds  []string
	}{{"[local] antes", hk.Local.Before}, {"[remoto] antes", hk.Remote.Before}, {"[remoto] depois", hk.Remote.After}, {"[local] depois", hk.Local.After}} {
		for _, c := range g.cmds {
			fmt.Fprintf(a.out, "  > %s%s: %s\n", prefix, g.label, esc(c))
		}
	}
}

// escapable: controle (ESC, CR, LF, C1), formato (bidi como U+202E, que troca a ordem visual do nome)
// e separadores de linha/parágrafo.
func escapable(r rune) bool { return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) }

// esc troca esses caracteres, e cada byte inválido em UTF-8, por \xNN ou \uNNNN: caminhos e erros do destino não podem reescrever
// o terminal, forjar linhas nem disfarçar nomes no plano antes de "Aplicar?".
func esc(s string) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, escapable) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		i += n
		switch {
		case r == utf8.RuneError && n == 1: // 0x9b solto é o CSI num terminal que não está em UTF-8
			fmt.Fprintf(&b, `\x%02x`, s[i-1])
		case !escapable(r):
			b.WriteRune(r)
		case r < 0x100:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String()
}

// lineWriter junta a saída de um hook até o \n e a escreve em a.err sem segredos e sem controles de terminal.
type lineWriter struct {
	a   *app
	buf []byte
}

func (l *lineWriter) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	if len(l.buf) > 64<<10 && bytes.IndexByte(l.buf, '\n') < 0 { // linha sem fim não pode crescer sem limite
		// guarda a cauda (maior segredo - 1 bytes): um segredo cortado ao meio não seria mascarado em nenhuma das metades
		k := 0
		for _, s := range l.a.secrets {
			k = max(k, len(s)-1)
		}
		buf := []byte(l.a.scrub(string(l.buf))) // mascara o que já chegou inteiro antes de cortar
		k = min(k, len(buf))
		cut := len(buf) - k
		l.emit(buf[:cut])
		l.buf = append([]byte(nil), buf[cut:]...)
	}
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		l.emit(l.buf[:i])
		l.buf = l.buf[i+1:]
	}
}

// emit escreve uma linha. Um \r no meio (barra de progresso) vira outra linha, para nada ser reescrito.
func (l *lineWriter) emit(b []byte) {
	for _, s := range strings.Split(strings.TrimRight(l.a.scrub(plain(string(b))), "\r"), "\r") {
		cells := strings.Split(s, "\t") // a tabulação é inofensiva, e o esc a trocaria por \x09
		for i := range cells {
			cells[i] = esc(cells[i])
		}
		fmt.Fprintln(l.a.err, strings.Join(cells, "\t"))
	}
}

// ansi são as sequências de cor, cursor, título e link que os programas mandam para um terminal.
var ansi = regexp.MustCompile("\x1b(?:\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(?:\x07|\x1b\\\\))")

// plain tira essas sequências do texto de um hook. Vem antes do scrub: uma cor no meio de um segredo o esconderia do filtro.
func plain(s string) string { return ansi.ReplaceAllString(s, "") }

func (l *lineWriter) flush() {
	if len(l.buf) > 0 {
		l.emit(l.buf)
		l.buf = nil
	}
}

func (a *app) scrub(s string) string {
	// do maior para o menor: um segredo contido em outro deixaria o resto do maior à mostra
	secs := slices.SortedFunc(slices.Values(a.secrets), func(x, y string) int { return len(y) - len(x) })
	for _, sec := range secs {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "***")
		}
	}
	return s
}

// notice é a linha do aviso de versão (design §7.8). Passa por esc: o texto vem de fora.
func notice(i *update.Info) string {
	if i.Current == "dev" {
		return esc(fmt.Sprintf("última release: v%s: %s", i.Latest, i.URL))
	}
	return esc(fmt.Sprintf("deployer v%s disponível (você usa v%s): %s", i.Latest, i.Current, i.URL))
}

// waitUpdate espera a consulta por no máximo 2 s depois do fim do trabalho; ch nil ou vazio devolve nil.
func waitUpdate(ch <-chan *update.Info) *update.Info {
	if ch == nil {
		return nil
	}
	select {
	case i := <-ch:
		return i
	case <-time.After(2 * time.Second):
		return nil
	}
}

func printHooks(w io.Writer, prefix string, hooks config.Hooks) {
	for _, h := range []struct {
		n string
		l []string
	}{{"hooks.local.before", hooks.Local.Before}, {"hooks.local.after", hooks.Local.After}, {"hooks.remote.before", hooks.Remote.Before}, {"hooks.remote.after", hooks.Remote.After}} {
		for _, c := range h.l {
			fmt.Fprintf(w, "  %s%s: %s\n", prefix, h.n, esc(c))
		}
	}
}

// printTrust lista o que o config faria de sensível, para a pessoa decidir se confia.
func printTrust(w io.Writer, cfgPath string, s trust.Summary) {
	fmt.Fprintf(w, "deployer.json: %s\n", esc(cfgPath))
	printSummary(w, s)
	for _, p := range s.Projects {
		fmt.Fprintf(w, "\nprojeto %s:\n", esc(p.Project))
		printSummary(w, p)
	}
}

func printSummary(w io.Writer, s trust.Summary) {
	if s.Dir != "" {
		fmt.Fprintf(w, "pasta do projeto: %s\n", esc(s.Dir))
	}
	if s.EnvFile != "" {
		fmt.Fprintf(w, "env_file: %s (dá valor às variáveis abaixo; confira também esse arquivo)\n", esc(s.EnvFile))
	}
	for _, t := range s.Targets {
		fmt.Fprintf(w, "alvo %s:\n", esc(t.Name))
		if t.Server != "" {
			fmt.Fprintf(w, "  servidor: %s\n", esc(t.Server))
		}
		if t.LocalPath != "" {
			fmt.Fprintf(w, "  path local: %s\n", esc(t.LocalPath))
		}
		if t.RemoteKey != "" {
			fmt.Fprintf(w, "  key em outra máquina: %s\n", esc(t.RemoteKey))
		}
		for _, f := range t.SecretFiles {
			fmt.Fprintf(w, "  %s: %s\n", esc(f.Field), esc(f.Name))
		}
		printHooks(w, "", t.Hooks)
		for _, d := range slices.Sorted(maps.Keys(t.Files)) {
			if s.Project != "" {
				fmt.Fprintf(w, "  send_as: %s \u2192 %s\n", esc(t.Files[d]), esc(d))
				continue
			}
			fmt.Fprintf(w, "  files: %s \u2190 %s\n", esc(d), esc(t.Files[d]))
		}
		for _, l := range slices.Sorted(maps.Keys(t.Links)) {
			how := ""
			if t.Links[l].IfExists != "" {
				how = " (if_exists: " + t.Links[l].IfExists + ")"
			}
			fmt.Fprintf(w, "  symlinks: %s \u2192 %s%s\n", esc(l), esc(t.Links[l].To), how)
		}
		for _, r := range t.Owner {
			fmt.Fprintf(w, "  owner: %s \u2192 %s\n", esc(r.Pattern), esc(r.Owner))
		}
		for _, p := range t.Pull {
			fmt.Fprintf(w, "  pull %s: %s \u2192 %s\n", esc(p.Name), esc(p.From), esc(p.To))
			printHooks(w, "pull "+esc(p.Name)+" ", p.Hooks)
		}
		for _, v := range t.Vars {
			fmt.Fprintf(w, "  ${%s} em %s\n", esc(v.Name), esc(v.Field))
		}
	}
	if s.SourceOutside != "" {
		what := "source"
		if s.Project != "" {
			what = "origem"
		}
		fmt.Fprintf(w, "%s fora da pasta do config: %s\n", what, esc(s.SourceOutside))
	}
	for _, v := range s.Vars {
		fmt.Fprintf(w, "  ${%s} em %s\n", esc(v.Name), esc(v.Field))
	}
}
