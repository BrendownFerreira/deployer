// Package scan varre a origem, aplica exclusões e permissões e calcula hashes.
package scan

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/BrendownFerreira/deployer/internal/manifest"
	"github.com/BrendownFerreira/deployer/internal/match"
	"github.com/BrendownFerreira/deployer/internal/perm"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/zeebo/xxh3"
)

var ErrCaseCollision = errors.New("case collision")

type Result struct {
	Entries  []manifest.Entry
	Warnings []string
}

func Scan(ctx context.Context, src string, m *match.Matcher, r *perm.Resolver, cacheFile string) (Result, error) {
	var res Result
	seen := map[string]string{} // minúsculo -> nome original
	// uma origem que não dá para listar não pode parecer vazia: o plano apagaria tudo no destino
	if fi, err := os.Stat(src); errors.Is(err, fs.ErrNotExist) {
		return res, fmt.Errorf("a pasta de source não existe (se ela vem de um build, rode-o antes): %s", src)
	} else if err != nil {
		return res, err
	} else if !fi.IsDir() {
		return res, errors.New("a origem (source) não é uma pasta")
	}
	// a barra no fim faz o WalkDir seguir a raiz quando ela é um link (symlink ou junction)
	err := filepath.WalkDir(src+string(filepath.Separator), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if !d.IsDir() && transport.IsTemp(rel) { // sobra de um pull interrompido
			return nil
		}
		if m.Excluded(rel, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			res.Warnings = append(res.Warnings, "symlink ignorado: "+rel)
			return nil
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			res.Warnings = append(res.Warnings, "ignorado (não é arquivo regular): "+rel)
			return nil
		}
		low := strings.ToLower(rel)
		if prev, ok := seen[low]; ok {
			return fmt.Errorf("%w: %q e %q", ErrCaseCollision, prev, rel)
		}
		seen[low] = rel
		e := manifest.Entry{Path: rel, Kind: manifest.File, Mode: manifest.ModeString(r.Mode(rel, d.IsDir()))}
		if d.IsDir() {
			e.Kind = manifest.Dir
		} else {
			info, err := d.Info()
			if err != nil {
				return err
			}
			e.Size, e.MTime = info.Size(), info.ModTime()
		}
		res.Entries = append(res.Entries, e)
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	sort.Slice(res.Entries, func(i, j int) bool { return res.Entries[i].Path < res.Entries[j].Path })

	cache := loadCache(cacheFile)
	next := map[string]cacheEntry{}
	var todo []int
	for i := range res.Entries {
		e := &res.Entries[i]
		if e.Kind != manifest.File {
			continue
		}
		if c, ok := cache[e.Path]; ok && c.Size == e.Size && c.MTime == e.MTime.UnixNano() {
			e.Hash = c.Hash
			next[e.Path] = c
			continue
		}
		todo = append(todo, i)
	}

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		hashErr error
		jobs    = make(chan int)
	)
	for range runtime.NumCPU() {
		wg.Go(func() {
			for i := range jobs {
				e := &res.Entries[i]
				h, err := HashFile(filepath.Join(src, filepath.FromSlash(e.Path)))
				mu.Lock()
				if err != nil && hashErr != nil {
					hashErr = fmt.Errorf("%w; %w", hashErr, err)
				} else if err != nil {
					hashErr = err
				} else {
					e.Hash = h
					next[e.Path] = cacheEntry{e.Size, e.MTime.UnixNano(), h}
				}
				mu.Unlock()
			}
		})
	}
feed:
	for _, i := range todo {
		select {
		case jobs <- i:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if hashErr != nil {
		return Result{}, hashErr
	}
	if err := saveCache(cacheFile, next); err != nil {
		res.Warnings = append(res.Warnings, "cache de hash não gravado: "+err.Error())
	}
	return res, nil
}

// HashFile devolve o hash xxh3-128 (hex) do conteúdo de path.
func HashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := xxh3.New128()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	s := h.Sum128().Bytes()
	return hex.EncodeToString(s[:]), nil
}
