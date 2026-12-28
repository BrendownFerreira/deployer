package skill

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BrendownFerreira/deployer/internal/paths"
)

// Agent é um agente de código: onde ele lê skills e que sinais ele deixa.
type Agent struct {
	Name, Title string
	Dir         string   // raiz de skills, a mesma abaixo da home e do projeto
	marks       []string // pastas na home que mostram que o agente está instalado
	signs       []string // arquivos e pastas que mostram que o projeto o usa
	Refs        []string // arquivos de instrução do projeto que ele lê
}

const agentsDir, claudeDir = ".agents/skills", ".claude/skills"

// Agents é a tabela de agentes, na ordem em que a lista aparece.
// Conferida na documentação oficial de cada um em 2026-12-27; fontes em docs/design/projects.md.
var Agents = []Agent{
	{"claude", "Claude Code", claudeDir, []string{".claude"}, []string{".claude", "CLAUDE.md"}, []string{"CLAUDE.md"}},
	{"codex", "Codex", agentsDir, []string{".codex"}, []string{".codex", ".agents", "AGENTS.md"}, []string{"AGENTS.md"}},
	{"gemini", "Gemini CLI", agentsDir, []string{".gemini"}, []string{".gemini", "GEMINI.md"}, []string{"GEMINI.md"}},
	{"cursor", "Cursor", agentsDir, []string{".cursor"}, []string{".cursor"}, []string{"AGENTS.md"}},
	{"copilot", "GitHub Copilot", agentsDir, []string{".copilot"}, []string{".github/copilot-instructions.md"}, []string{"AGENTS.md", ".github/copilot-instructions.md"}},
	{"opencode", "OpenCode", agentsDir, []string{".config/opencode"}, []string{".opencode"}, []string{"AGENTS.md"}},
	{"devin", "Devin (Windsurf)", agentsDir, []string{".config/devin", ".codeium/windsurf"}, []string{".devin", ".windsurf"}, []string{"AGENTS.md"}},
	{"antigravity", "Antigravity", agentsDir, []string{".gemini/config", ".gemini/antigravity"}, nil, []string{"AGENTS.md"}},
}

// Dirs são as raízes de skills da tabela, sem repetir.
func Dirs() []string {
	var out []string
	for _, a := range Agents {
		if !slices.Contains(out, a.Dir) {
			out = append(out, a.Dir)
		}
	}
	return out
}

// Detected diz se o usuário tem o agente; home vazia não lê nada.
func (a Agent) Detected(home string) bool {
	return home != "" && slices.ContainsFunc(a.marks, func(m string) bool {
		fi, err := os.Stat(filepath.Join(home, filepath.FromSlash(m)))
		return err == nil && fi.IsDir()
	})
}

// InProject diz se o projeto em root tem sinal do agente. O projeto ainda não é confiável:
// um link dele para outra máquina não é seguido.
func (a Agent) InProject(root string) bool {
	return slices.ContainsFunc(a.signs, func(s string) bool {
		p := filepath.Join(root, filepath.FromSlash(s))
		if paths.Remote(root, p) {
			return false
		}
		_, err := os.Lstat(p)
		return err == nil
	})
}

const refOpen, refClose = "<!-- deployer:skill -->", "<!-- /deployer:skill -->"

var bom = []byte("\xef\xbb\xbf")

// ErrKept marca o arquivo que Reference deixou como estava de propósito: é aviso, não falha.
var ErrKept = errors.New("arquivo não alterado")

// Reference põe, ou troca no lugar, o bloco que manda ler a skill de dir no arquivo name do
// projeto root. Arquivo que não existe fica sem existir.
func Reference(root, name, dir string) error {
	p := filepath.Join(root, filepath.FromSlash(name))
	if paths.Remote(root, p) { // antes de qualquer abertura: só um stat já conecta ao host
		return fmt.Errorf("%s: é um link para outra máquina; recusado", name)
	}
	if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	final := paths.Real(p)
	if _, ok := paths.Under(root, final); !ok {
		return fmt.Errorf("%s: é um link para fora do projeto; recusado", name)
	}
	fi, err := os.Stat(final)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s: não é um arquivo comum", name)
	}
	old, err := os.ReadFile(final)
	if err != nil {
		return err
	}
	data, err := withBlock(old, dir)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return rewrite(final, old, data)
}

// rewrite grava data por cima do próprio arquivo, só a partir do primeiro byte que muda: dono, ACL,
// atributos, modo e hardlinks continuam, e um arquivo somente leitura é respeitado.
func rewrite(path string, old, data []byte) error {
	if bytes.Equal(old, data) {
		return nil
	}
	i := 0
	for i < len(old) && i < len(data) && old[i] == data[i] {
		i++
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	put := func(b []byte) error {
		if _, err := f.WriteAt(b[i:], int64(i)); err != nil {
			return err
		}
		return f.Truncate(int64(len(b)))
	}
	if err = put(data); err != nil {
		_ = put(old) // tenta repor; o erro que interessa é o da gravação
	}
	return errors.Join(err, f.Close())
}

// withBlock devolve data com o bloco de referência; nada fora dele muda.
func withBlock(data []byte, dir string) ([]byte, error) {
	if bytes.HasPrefix(data, []byte{0xff, 0xfe}) || bytes.HasPrefix(data, []byte{0xfe, 0xff}) || bytes.IndexByte(data, 0) >= 0 {
		return nil, fmt.Errorf("%w: parece UTF-16 ou binário", ErrKept)
	}
	eol := "\n"
	if crlf := bytes.Count(data, []byte("\r\n")); crlf > bytes.Count(data, []byte("\n"))-crlf {
		eol = "\r\n"
	}
	block := refOpen + eol + "Antes de rodar `deployer` ou editar `deployer.json`, leia a skill `deployer` em `" +
		dir + "/deployer/SKILL.md`." + eol + refClose

	lines := bytes.SplitAfter(data, []byte("\n"))
	var opens, closes []int
	fence := "" // a cerca de código aberta: ``` ou ~~~, com o comprimento dela
	for i, l := range lines {
		if i == 0 {
			l = bytes.TrimPrefix(l, bom)
		}
		text := string(bytes.TrimRight(l, " \t\r\n"))
		indented := strings.TrimLeft(text, " ")
		mark := ""
		if len(text)-len(indented) < 4 && indented != "" && (indented[0] == '`' || indented[0] == '~') {
			mark = indented[:len(indented)-len(strings.TrimLeft(indented, indented[:1]))]
		}
		switch {
		case fence != "":
			if strings.HasPrefix(mark, fence) && mark == indented {
				fence = ""
			}
		case len(mark) >= 3 && (mark[0] == '~' || !strings.Contains(indented[len(mark):], "`")):
			fence = mark
		case text == refOpen:
			opens = append(opens, i)
		case text == refClose:
			closes = append(closes, i)
		}
	}
	var out []byte
	switch {
	case len(opens) == 0 && len(closes) == 0:
		if fence != "" { // o bloco cairia dentro do código e seria acrescentado de novo a cada vez
			return nil, fmt.Errorf("%w: cerca de código %s sem fechar", ErrKept, fence)
		}
		out = slices.Clone(data)
		if len(bytes.TrimPrefix(data, bom)) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
			out = append(out, eol...)
		}
		return append(out, block+eol...), nil
	case len(opens) == 1 && len(closes) == 1 && opens[0] < closes[0]:
		first, last := opens[0], closes[0]
		out = bytes.Join(lines[:first], nil)
		if first == 0 && bytes.HasPrefix(data, bom) {
			out = append(out, bom...)
		}
		end := lines[last][len(bytes.TrimRight(lines[last], "\r\n")):] // o fim de linha do fechamento fica como está
		out = append(append(out, block...), end...)
		return append(out, bytes.Join(lines[last+1:], nil)...), nil
	}
	return nil, fmt.Errorf("%w: marcadores %s sem par ou repetidos; acerte à mão", ErrKept, refOpen)
}
