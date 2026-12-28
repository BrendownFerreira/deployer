package skill_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/skill"
)

func put(t *testing.T, root, name, body string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func get(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A tabela de agentes: nome, raiz de skills, sinais no usuário e no projeto, arquivos de referência.
func TestAgentsDetection(t *testing.T) {
	want := []struct {
		name, dir          string
		marks, signs, refs []string
	}{
		{"claude", ".claude/skills", []string{".claude"}, []string{".claude", "CLAUDE.md"}, []string{"CLAUDE.md"}},
		{"codex", ".agents/skills", []string{".codex"}, []string{".codex", ".agents", "AGENTS.md"}, []string{"AGENTS.md"}},
		{"gemini", ".agents/skills", []string{".gemini"}, []string{".gemini", "GEMINI.md"}, []string{"GEMINI.md"}},
		{"cursor", ".agents/skills", []string{".cursor"}, []string{".cursor"}, []string{"AGENTS.md"}},
		{"copilot", ".agents/skills", []string{".copilot"}, []string{".github/copilot-instructions.md"}, []string{"AGENTS.md", ".github/copilot-instructions.md"}},
		{"opencode", ".agents/skills", []string{".config/opencode"}, []string{".opencode"}, []string{"AGENTS.md"}},
		{"devin", ".agents/skills", []string{".config/devin", ".codeium/windsurf"}, []string{".devin", ".windsurf"}, []string{"AGENTS.md"}},
		{"antigravity", ".agents/skills", []string{".gemini/config", ".gemini/antigravity"}, nil, []string{"AGENTS.md"}},
	}
	if len(skill.Agents) != len(want) {
		t.Fatalf("%d agentes na tabela, esperados %d", len(skill.Agents), len(want))
	}
	for i, w := range want {
		a := skill.Agents[i]
		if a.Name != w.name || a.Dir != w.dir || !slices.Equal(a.Refs, w.refs) {
			t.Errorf("%s: %+v", w.name, a)
		}
		if a.Detected(t.TempDir()) || a.InProject(t.TempDir()) || a.Detected("") {
			t.Errorf("%s: detectado sem sinal", w.name)
		}
		for _, m := range w.marks {
			home := t.TempDir()
			put(t, home, m+"/x", "")
			if !a.Detected(home) {
				t.Errorf("%s: não detectado por ~/%s", w.name, m)
			}
		}
		for _, s := range w.signs {
			proj := t.TempDir()
			if strings.HasSuffix(s, ".md") {
				put(t, proj, s, "")
			} else {
				put(t, proj, s+"/x", "")
			}
			if !a.InProject(proj) {
				t.Errorf("%s: não detectado no projeto por %s", w.name, s)
			}
		}
	}
	if got := skill.Dirs(); !slices.Equal(got, []string{".claude/skills", ".agents/skills"}) {
		t.Errorf("Dirs = %v", got)
	}
}

const (
	open_  = "<!-- deployer:skill -->"
	close_ = "<!-- /deployer:skill -->"
	phrase = "Antes de rodar `deployer` ou editar `deployer.json`, leia a skill `deployer` em `.agents/skills/deployer/SKILL.md`."
)

func block(eol string) string { return open_ + eol + phrase + eol + close_ + eol }

func reference(root, name string) error {
	return skill.Reference(root, name, ".agents/skills")
}

func TestReferenceBytes(t *testing.T) {
	old := open_ + "\nvelho\nmais\n" + close_
	for name, tc := range map[string]struct{ in, want string }{
		"LF":                        {"# a\n", "# a\n" + block("\n")},
		"CRLF":                      {"# a\r\nb\r\n", "# a\r\nb\r\n" + block("\r\n")},
		"predomina CRLF":            {"a\r\nb\nc\r\n", "a\r\nb\nc\r\n" + block("\r\n")},
		"BOM":                       {"\xef\xbb\xbf# a\n", "\xef\xbb\xbf# a\n" + block("\n")},
		"sem quebra final":          {"# a", "# a\n" + block("\n")},
		"sem quebra final CRLF":     {"a\r\nb", "a\r\nb\r\n" + block("\r\n")},
		"vazio":                     {"", block("\n")},
		"não UTF-8":                 {"caf\xe9\n", "caf\xe9\n" + block("\n")},
		"marcador no meio da linha": {"veja " + open_ + " aqui\n", "veja " + open_ + " aqui\n" + block("\n")},
		"troca no meio":             {"caf\xe9\n" + old + "\nfim\n", "caf\xe9\n" + block("\n") + "fim\n"},
		"troca CRLF com BOM":        {"\xef\xbb\xbf" + open_ + "\r\nx\r\n" + close_ + "\r\nfim", "\xef\xbb\xbf" + block("\r\n") + "fim"},
		"troca sem quebra final":    {"a\n" + old, "a\n" + strings.TrimSuffix(block("\n"), "\n")},
		"troca que encurta":         {open_ + "\n" + strings.Repeat("longo\n", 100) + close_ + "\nfim\n", block("\n") + "fim\n"},
		"espaço depois":             {open_ + "  \nx\n" + close_ + "\t\n", block("\n")},
		"marcador recuado":          {"  " + open_ + "\nx\n  " + close_ + "\n", "  " + open_ + "\nx\n  " + close_ + "\n" + block("\n")},
		"marcadores em cerca":       {"```md\n" + old + "\n```\n", "```md\n" + old + "\n```\n" + block("\n")},
		"cerca de tils":             {"~~~~\n```\n" + old + "\n~~~~\n", "~~~~\n```\n" + old + "\n~~~~\n" + block("\n")},
		"bloco depois da cerca":     {"```\n" + open_ + "\n```\n" + old + "\n", "```\n" + open_ + "\n```\n" + block("\n")},
		"crases no meio da linha":   {"``` a ``` b\n" + old + "\n", "``` a ``` b\n" + block("\n")},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			p := put(t, root, "AGENTS.md", tc.in)
			if err := reference(root, "AGENTS.md"); err != nil {
				t.Fatal(err)
			}
			if got := get(t, p); got != tc.want {
				t.Fatalf("\n%q\nqueria\n%q", got, tc.want)
			}
			long := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
			if err := os.Chtimes(p, long, long); err != nil {
				t.Fatal(err)
			}
			if err := reference(root, "AGENTS.md"); err != nil {
				t.Fatalf("segunda vez: %v", err)
			}
			after, _ := os.Stat(p)
			if get(t, p) != tc.want || !after.ModTime().Equal(long) {
				t.Fatal("sem mudança não se regrava")
			}
			if ents, _ := os.ReadDir(root); len(ents) != 1 {
				t.Fatalf("sobrou temporário: %v", ents)
			}
		})
	}
}

func TestReferenceKeeps(t *testing.T) {
	for name, in := range map[string]string{
		"aberto sem fechar": "a\n" + open_ + "\nb\n",
		"fecha sem abrir":   "a\n" + close_ + "\nb\n",
		"invertido":         close_ + "\n" + open_ + "\n",
		"dois blocos":       block("\n") + block("\n"),
		"cerca sem fechar":  "a\n```\nb\n",
		"UTF-16 LE":         "\xff\xfea\x00\n\x00",
		"UTF-16 BE":         "\xfe\xff\x00a\x00\n",
		"UTF-16 sem marca":  "a\x00\n\x00",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			p := put(t, root, "CLAUDE.md", in)
			if err := reference(root, "CLAUDE.md"); !errors.Is(err, skill.ErrKept) || get(t, p) != in {
				t.Fatalf("err=%v %q", err, get(t, p))
			}
		})
	}
}

func TestReferenceOnlyExisting(t *testing.T) {
	root := t.TempDir()
	if err := reference(root, "AGENTS.md"); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(root); len(ents) != 0 {
		t.Fatalf("criou %v", ents)
	}
}

// O arquivo é o mesmo depois da gravação: modo e segundo nome continuam, e somente leitura é respeitado.
func TestReferenceWritesInPlace(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "AGENTS.md", "a\n")
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(root, "outro.md")
	if err := os.Link(p, other); err != nil {
		t.Skipf("sem hardlink: %v", err)
	}
	before, _ := os.Stat(p)
	if err := reference(root, "AGENTS.md"); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(p)
	if get(t, other) != "a\n"+block("\n") || after.Mode() != before.Mode() || !os.SameFile(before, after) {
		t.Fatalf("o arquivo foi trocado: %q %v", get(t, other), after.Mode())
	}
}

func TestReferenceReadOnly(t *testing.T) {
	if runtime.GOOS != "windows" && os.Geteuid() == 0 {
		t.Skip("root grava em somente leitura")
	}
	root := t.TempDir()
	p := put(t, root, "AGENTS.md", "a\n")
	if err := os.Chmod(p, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
	if err := reference(root, "AGENTS.md"); err == nil || errors.Is(err, skill.ErrKept) || get(t, p) != "a\n" {
		t.Fatalf("err=%v %q", err, get(t, p))
	}
}

func TestReferenceLinks(t *testing.T) {
	root := t.TempDir()
	target := put(t, root, "docs/regras.md", "a\n")
	link := filepath.Join(root, "AGENTS.md")
	if err := os.Symlink(filepath.Join("docs", "regras.md"), link); err != nil {
		t.Skipf("sem permissão para criar symlink: %v", err)
	}
	if err := reference(root, "AGENTS.md"); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 || get(t, target) != "a\n"+block("\n") {
		t.Fatalf("o link não foi mantido: %q", get(t, target))
	}
	outside := put(t, t.TempDir(), "fora.md", "x\n")
	if err := os.Symlink(outside, filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if err := reference(root, "CLAUDE.md"); err == nil || errors.Is(err, skill.ErrKept) || get(t, outside) != "x\n" {
		t.Fatalf("link para fora seguido: err=%v %q", err, get(t, outside))
	}
}
