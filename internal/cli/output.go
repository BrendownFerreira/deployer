package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/BrendownFerreira/deployer/internal/manifest"
	"github.com/BrendownFerreira/deployer/internal/plan"
	"github.com/BrendownFerreira/deployer/internal/update"
)

// report é o objeto JSON único de --json (design §7.7, "format": 1). Error só aparece quando o comando falha.
type report struct {
	Format   int          `json:"format"`
	Command  string       `json:"command"`
	Target   string       `json:"target"`
	Plan     *jsonPlan    `json:"plan"`
	Result   *jsonResult  `json:"result"`
	Warnings []string     `json:"warnings"`
	Update   *update.Info `json:"update"` // aviso de versão (design §7.8); null quando não há
	Error    string       `json:"error,omitempty"`
	Version  string       `json:"version,omitempty"` // só em version --check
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
	Uploaded []string      `json:"uploaded"`
	Deleted  []string      `json:"deleted"`
	Chmodded []string      `json:"chmodded"`
	Failed   []jsonFailure `json:"failed"`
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
	return &jsonPlan{p.FirstDeploy, nz(p.Mkdir), nz(p.Upload), ch, nz(p.Delete), nz(p.RemoveDir), nz(p.Drift), nz(p.Foreign), nz(p.UntrackedOverwritten), fl}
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
			fmt.Fprintf(a.out, "  ... e mais %d (use -v para listar tudo)\n", len(items)-listLimit)
			break
		}
		fmt.Fprintf(a.out, "  %s %s\n", mark, esc(it))
	}
}

func (a *app) printPlan(target string, p plan.Plan, files []string, verbose bool) {
	first := ""
	if p.FirstDeploy {
		first = " (primeiro deploy)"
	}
	fmt.Fprintf(a.out, "Plano para %s%s: enviar %d, apagar %d, chmod %d, pastas novas %d, pastas a remover %d, divergências %d, estrangeiros %d, sobrescritos não rastreados %d\n",
		esc(target), first, len(p.Upload), len(p.Delete), len(p.Chmod), len(p.Mkdir), len(p.RemoveDir), len(p.Drift), len(p.Foreign), len(p.UntrackedOverwritten))
	a.section("Divergências (alterados no destino, serão sobrescritos)", "!", p.Drift, verbose)
	a.section("Pastas novas", "+", p.Mkdir, verbose)
	a.section("Enviar", "+", p.Upload, verbose)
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
		fmt.Fprintf(a.out, "Arquivos de files (%d):\n", len(files))
		for _, d := range files {
			mark := "="
			if slices.Contains(p.Upload, d) {
				mark = "+"
			}
			fmt.Fprintf(a.out, "  %s %s\n", mark, esc(d))
		}
	}
	if p.Empty() {
		fmt.Fprintln(a.out, "Nada a fazer.")
	}
}

// escapable: controle (ESC, CR, LF, C1), formato (bidi como U+202E, que troca a ordem visual do nome)
// e separadores de linha/parágrafo.
func escapable(r rune) bool { return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) }

// esc troca esses caracteres por \xNN ou \uNNNN: caminhos e erros do destino não podem reescrever
// o terminal, forjar linhas nem disfarçar nomes no plano antes de "Aplicar?".
func esc(s string) string {
	if !strings.ContainsFunc(s, escapable) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch {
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

func (a *app) scrub(s string) string {
	for _, sec := range a.secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "***")
		}
	}
	return s
}

// notice é a linha do aviso de versão (design §7.8). Passa por esc: o texto vem de fora.
func notice(i *update.Info) string {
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
