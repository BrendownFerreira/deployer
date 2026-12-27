// Package manifest define o manifesto de um deploy e sua serialização.
package manifest

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"
)

type Kind string

const (
	File Kind = "file"
	Dir  Kind = "dir"
)

type Entry struct {
	Path   string    `json:"path"`
	Kind   Kind      `json:"type"`
	Size   int64     `json:"size,omitempty"`
	Hash   string    `json:"hash,omitempty"`
	Mode   string    `json:"mode"`
	RSize  int64     `json:"rsize,omitempty"`
	RMTime time.Time `json:"rmtime,omitzero"`
	Files  bool      `json:"files,omitempty"` // veio de "files": nunca apagado pelo deployer
	Chown  bool      `json:"chown,omitempty"` // a troca de dono pedida ainda não foi feita
	MTime  time.Time `json:"-"`               // mtime local, só para o cache de hash
}

type Manifest struct {
	Format  int       `json:"format"`
	Hash    string    `json:"hash"`
	Created time.Time `json:"created"`
	Origin  string    `json:"origin"`
	Entries []Entry   `json:"entries"`
}

// Index mapeia caminho -> entrada (ponteiros para o slice original).
func (m *Manifest) Index() map[string]*Entry {
	idx := make(map[string]*Entry, len(m.Entries))
	for i := range m.Entries {
		idx[m.Entries[i].Path] = &m.Entries[i]
	}
	return idx
}

func ModeString(m uint32) string { return fmt.Sprintf("%04o", m) }

func ParseMode(s string) (uint32, error) {
	v, err := strconv.ParseUint(s, 8, 32)
	if err != nil {
		return 0, fmt.Errorf("modo inválido %q: %w", s, err)
	}
	return uint32(v), nil
}

// Encode serializa o manifesto, forçando Format=1.
func (m *Manifest) Encode() ([]byte, error) {
	m.Format = 1
	return json.MarshalIndent(m, "", "  ")
}

// Decode lê um manifesto e rejeita formatos desconhecidos. name só aparece nas mensagens de erro.
func Decode(b []byte, name string) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("manifesto %s: %w", name, err)
	}
	if m.Format != 1 {
		return nil, fmt.Errorf("manifesto %s: formato %d não suportado", name, m.Format)
	}
	return &m, nil
}

// Save grava o manifesto em path, forçando Format=1.
func (m *Manifest) Save(path string) error {
	b, err := m.Encode()
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func Load(path string) (*Manifest, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Decode(b, path)
}
