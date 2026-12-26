// Package skill embute a skill de uso para agentes e a instala em uma pasta de skills (design §7.9).
// Os caminhos padrão das ferramentas de agente ficam só aqui.
package skill

import (
	"bufio"
	_ "embed"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

//go:embed SKILL.md
var text []byte

const (
	placeholder = "\ndeployer-version: dev\n" // linha do SKILL.md do repositório, trocada por Render
	versionKey  = "deployer-version:"
)

// Render devolve o SKILL.md com a versão do binário no frontmatter.
func Render(version string) []byte {
	version = strings.NewReplacer("\r", "", "\n", "").Replace(version) // a versão não pode abrir outro campo do frontmatter
	return []byte(strings.Replace(string(text), placeholder, "\n"+versionKey+" "+version+"\n", 1))
}

// DefaultDir é a raiz de skills do usuário: ~/.claude/skills.
func DefaultDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "skills"), nil
}

// ProjectDir é a raiz de skills do projeto atual: ./.claude/skills (absoluta quando dá).
func ProjectDir() string {
	p := filepath.Join(".claude", "skills")
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// Install grava <rootDir>/deployer/SKILL.md e não toca em mais nada. A escrita é atômica
// (arquivo temporário na mesma pasta + rename); um symlink no lugar do arquivo é recusado.
func Install(rootDir, version string) (string, error) {
	dir := filepath.Join(rootDir, "deployer")
	dst := filepath.Join(dir, "SKILL.md")
	if fi, err := os.Lstat(dst); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s é um link simbólico; remova-o para instalar", dst)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".SKILL.md.*.tmp")
	if err != nil {
		return "", err
	}
	_, err = tmp.Write(Render(version))
	if err == nil {
		err = tmp.Chmod(0o644)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), dst) // se dst virar symlink agora, o rename troca o link em vez de segui-lo
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	return dst, nil
}

// Installed diz se há um <rootDir>/deployer/SKILL.md.
func Installed(rootDir string) bool {
	_, err := os.Stat(filepath.Join(rootDir, "deployer", "SKILL.md"))
	return err == nil
}

// InstalledVersion lê deployer-version do frontmatter de <rootDir>/deployer/SKILL.md.
func InstalledVersion(rootDir string) (string, bool) {
	f, err := os.Open(filepath.Join(rootDir, "deployer", "SKILL.md"))
	if err != nil {
		return "", false
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, 8<<10)) // o frontmatter é curto; arquivo estranho não vira leitura grande
	if !sc.Scan() || sc.Text() != "---" {
		return "", false
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "---" {
			break
		}
		if v, ok := strings.CutPrefix(line, versionKey); ok {
			v = strings.TrimSpace(v)
			return v, v != ""
		}
	}
	return "", false
}
