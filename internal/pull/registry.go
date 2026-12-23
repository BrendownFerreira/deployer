package pull

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/internal/transport/local"
)

// Key identifica o registro de uma origem. Só o SHA-256 dela vai para o disco.
type Key struct {
	Config, Target, Type, Host   string
	Port                         int
	User, TargetPath, SourcePath string
	Dest                         string
}

// KeyOf monta a chave da origem src do alvo tg, gravada em dest.
func KeyOf(cfgPath string, tg *config.Target, dest string, src *config.PullSource) Key {
	return Key{
		Config: paths.Real(cfgPath), Target: tg.Name, Type: tg.Type, Host: tg.Host, Port: tg.Port,
		User: tg.User, TargetPath: tg.Path, SourcePath: src.Path, Dest: paths.Real(dest),
	}
}

// Registry é o que já veio de uma origem. Não é seguro para uso concorrente.
type Registry struct {
	file       string
	files, set map[string]Rec // o que estava no disco, e o que Set recebeu nesta execução
}

type registryFile struct {
	Files map[string]Rec `json:"files"`
}

// OpenRegistry lê o registro de k em dir (paths.StateDir()).
func OpenRegistry(dir string, k Key) *Registry {
	b, _ := json.Marshal(k) // só textos e um int: não falha
	sum := sha256.Sum256(b)
	file := filepath.Join(dir, "pull", hex.EncodeToString(sum[:])+".json")
	return &Registry{file: file, files: load(file), set: map[string]Rec{}}
}

// load: ilegível ou corrompido vale como vazio, porque o pior caso é um verify ou conflict.
func load(file string) map[string]Rec {
	var f registryFile
	b, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(b, &f) != nil || f.Files == nil {
		return map[string]Rec{}
	}
	return f.Files
}

// Get devolve o registro de rel, ou nil.
func (g *Registry) Get(rel string) *Rec {
	r, ok := g.set[rel]
	if !ok {
		r, ok = g.files[rel]
	}
	if !ok {
		return nil
	}
	return &r
}

// Set anota rel; só Save grava.
func (g *Registry) Set(rel string, r Rec) { g.set[rel] = r }

// Save relê o arquivo, põe por cima o que Set recebeu e o troca de forma atômica.
// shortcut: sem trava; dois Save ao mesmo tempo podem perder entradas, que viram verify ou conflict no próximo pull.
func (g *Registry) Save(ctx context.Context) error {
	if len(g.set) == 0 {
		return nil
	}
	files := maps.Clone(g.files) // a releitura que falha não apaga o que já foi lido
	maps.Copy(files, load(g.file))
	maps.Copy(files, g.set)
	b, err := json.Marshal(registryFile{files})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(g.file), 0o700); err != nil {
		return err
	}
	return local.New(1).Write(ctx, filepath.ToSlash(g.file), bytes.NewReader(b), 0o600)
}
