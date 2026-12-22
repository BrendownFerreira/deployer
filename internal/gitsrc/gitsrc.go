// Package gitsrc publica um commit em vez da pasta de trabalho: confere a árvore e o ramo e
// exporta o commit (git archive) para uma pasta temporária.
package gitsrc

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Head é o que vai ser publicado.
type Head struct {
	Commit, Short, Branch string // Branch "HEAD" = destacado
	OnRemote              bool   // algum ramo remoto contém o commit
}

func git(dir string, args ...string) (string, error) {
	var out, errb bytes.Buffer
	c := exec.Command("git", append([]string{"-C", dir}, args...)...)
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimRight(out.String(), "\r\n"), nil
}

// Inspect exige a árvore limpa (arquivo novo conta) e, com branch != "", o ramo esperado.
func Inspect(dir, branch string, anyBranch bool) (Head, error) {
	var h Head
	dirty, err := git(dir, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return h, err
	}
	if dirty != "" {
		lines := strings.Split(dirty, "\n")
		return h, fmt.Errorf("há alterações não commitadas (arquivos novos incluídos); faça o commit antes de publicar:\n%s",
			strings.Join(lines[:min(len(lines), 10)], "\n"))
	}
	if h.Commit, err = git(dir, "rev-parse", "HEAD"); err != nil {
		return h, err
	}
	if h.Short, err = git(dir, "rev-parse", "--short", "HEAD"); err != nil {
		return h, err
	}
	if h.Branch, err = git(dir, "rev-parse", "--abbrev-ref", "HEAD"); err != nil {
		return h, err
	}
	if branch != "" && h.Branch != branch && !anyBranch {
		return h, fmt.Errorf("o ramo atual é %q (commit %s) e este alvo publica %q; troque de ramo ou use --any-branch", h.Branch, h.Short, branch)
	}
	remotes, err := git(dir, "branch", "-r", "--contains", h.Commit)
	h.OnRemote = err == nil && remotes != ""
	return h, nil
}

// Export grava em dst o conteúdo de commit (respeita export-ignore, sem conversão CRLF) e por cima
// copia cada caminho de include da pasta de trabalho (artefatos de build ignorados pelo git).
func Export(dir, commit, dst string, include []string) (warnings []string, err error) {
	root, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	prefix, err := git(dir, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	tarFile, err := os.CreateTemp("", "deployer-archive-*.tar")
	if err != nil {
		return nil, err
	}
	tarFile.Close()
	defer os.Remove(tarFile.Name())
	spec := commit
	if p := strings.TrimSuffix(prefix, "/"); p != "" {
		spec += ":" + p
	}
	if _, err := git(root, "-c", "core.autocrlf=false", "-c", "core.eol=lf", "archive", "--format=tar", "-o", tarFile.Name(), spec); err != nil {
		return nil, err
	}
	f, err := os.Open(tarFile.Name())
	if err != nil {
		return nil, err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	for {
		hd, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return warnings, err
		}
		if hd.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if !filepath.IsLocal(hd.Name) {
			return warnings, fmt.Errorf("caminho inválido no commit: %s", hd.Name)
		}
		p := filepath.Join(dst, filepath.FromSlash(hd.Name))
		switch hd.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(p, 0o755)
		case tar.TypeReg:
			err = writeFile(p, tr)
		default:
			warnings = append(warnings, "ignorado no commit (não é arquivo comum): "+hd.Name)
		}
		if err != nil {
			return warnings, err
		}
	}
	for _, inc := range include {
		if !filepath.IsLocal(inc) {
			return warnings, fmt.Errorf("git.include inválido: %s", inc)
		}
		if err := replace(filepath.Join(dir, inc), filepath.Join(dst, inc)); err != nil {
			return warnings, fmt.Errorf("git.include %s: %w", inc, err)
		}
	}
	return warnings, nil
}

func writeFile(p string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// replace troca dst por uma cópia de src (arquivo ou pasta). src ausente é erro: o build não gerou.
func replace(src, dst string) error {
	if _, err := os.Stat(src); err != nil {
		return err
	}
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		return writeFile(filepath.Join(dst, rel), f)
	})
}
