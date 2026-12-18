package scan

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type cacheEntry struct {
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime_ns"`
	Hash  string `json:"hash"`
}

// loadCache devolve um mapa vazio se o arquivo não existe ou está corrompido (cache é descartável).
func loadCache(file string) map[string]cacheEntry {
	c := map[string]cacheEntry{}
	if file == "" {
		return c
	}
	if b, err := os.ReadFile(file); err == nil {
		if json.Unmarshal(b, &c) != nil {
			return map[string]cacheEntry{}
		}
	}
	return c
}

func saveCache(file string, c map[string]cacheEntry) error {
	if file == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}
