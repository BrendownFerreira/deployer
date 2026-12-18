// Package state guarda manifestos, log e lock de cada alvo fora do projeto (§6).
// Tudo passa pelo transport.Transport de Location.T, então funciona igual local ou remoto.
package state

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/manifest"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/local"
)

const (
	logName     = "deploys.log"
	logKeep     = 200
	defaultKeep = 5
	manPrefix   = "manifest-"
	manSuffix   = ".json"
	manStamp    = "20060102T150405Z"
)

type Location struct {
	T       transport.Transport
	Dir     string // caminho de transporte ("/") da pasta do alvo
	Remote  bool
	Warning string
}

// TargetID identifica o alvo: 12 primeiros hex do sha256 de type, host, port, path e user.
func TargetID(t *config.Target) string {
	sum := sha256.Sum256([]byte(t.Type + "\x00" + t.Host + "\x00" + strconv.Itoa(t.Port) + "\x00" + t.Path + "\x00" + t.User))
	return hex.EncodeToString(sum[:])[:12]
}

// Locate escolhe onde fica o estado (§6.1). remote pode ser nil quando o alvo não tem conexão.
func Locate(ctx context.Context, tg *config.Target, remote transport.Transport) (Location, error) {
	id := TargetID(tg)
	if tg.StateDir != "" {
		if remote == nil {
			return Location{}, errors.New("state_dir exige uma conexão com o destino")
		}
		return Location{T: remote, Dir: transport.Join(tg.StateDir, id), Remote: true}, nil
	}
	warn := "estado guardado só nesta máquina"
	if tg.Type == "sftp" && remote != nil {
		home, err := remote.Home(ctx)
		if err == nil {
			return Location{T: remote, Dir: transport.Join(home, ".local/state/deployer", id), Remote: true}, nil
		}
		warn += " (home do destino indisponível: " + err.Error() + ")"
	}
	dir, err := paths.StateDir()
	if err != nil {
		return Location{}, err
	}
	return Location{T: local.New(1), Dir: transport.Join(filepath.ToSlash(dir), id), Warning: warn}, nil
}

// isManifestName aceita só manifest-<timestamp>.json; qualquer outro nome é ignorado, nunca apagado.
func isManifestName(n string) bool {
	if !strings.HasPrefix(n, manPrefix) || !strings.HasSuffix(n, manSuffix) || len(n) <= len(manPrefix)+len(manSuffix) {
		return false
	}
	_, err := time.Parse(manStamp, n[len(manPrefix):len(n)-len(manSuffix)])
	return err == nil
}

// manifests devolve os nomes de manifesto existentes, em ordem crescente.
func manifests(ctx context.Context, l Location) ([]string, error) {
	infos, err := l.T.List(ctx, l.Dir, nil)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, i := range infos {
		if isManifestName(i.Path) && !i.Dir {
			out = append(out, i.Path)
		}
	}
	sort.Strings(out)
	return out, nil
}

func readAll(ctx context.Context, l Location, name string) ([]byte, error) {
	rc, err := l.T.Read(ctx, transport.Join(l.Dir, name))
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

// Latest devolve o manifesto mais recente, ou nil quando não há nenhum. Um manifesto ilegível
// vira aviso e conta como ausente (primeiro deploy), em vez de travar plan e push para sempre.
func Latest(ctx context.Context, l Location) (m *manifest.Manifest, warning string, err error) {
	names, err := manifests(ctx, l)
	if err != nil || len(names) == 0 {
		return nil, "", err
	}
	last := names[len(names)-1]
	b, err := readAll(ctx, l, last)
	if err != nil {
		return nil, "", err
	}
	if m, err = manifest.Decode(b, transport.Join(l.Dir, last)); err != nil {
		return nil, err.Error() + "; tratado como primeiro deploy", nil
	}
	return m, "", nil
}

// Save grava um manifesto novo e apaga os mais antigos além de keep.
func Save(ctx context.Context, l Location, m *manifest.Manifest, keep int) error {
	if keep < 1 {
		keep = defaultKeep
	}
	b, err := m.Encode()
	if err != nil {
		return err
	}
	if err := l.T.Mkdir(ctx, l.Dir); err != nil {
		return err
	}
	names, err := manifests(ctx, l)
	if err != nil {
		return err
	}
	// O nome tem resolução de 1 s; se já existe um igual ou mais novo, o novo fica 1 s depois
	// do último, para manter o nome único e a ordem lexicográfica igual à cronológica.
	at := time.Now().UTC().Truncate(time.Second)
	if len(names) > 0 {
		last := names[len(names)-1]
		if lt, _ := time.Parse(manStamp, last[len(manPrefix):len(last)-len(manSuffix)]); !lt.Before(at) {
			at = lt.Add(time.Second)
		}
	}
	name := manPrefix + at.Format(manStamp) + manSuffix
	if err := l.T.Write(ctx, transport.Join(l.Dir, name), bytes.NewReader(b), 0o600); err != nil {
		return err
	}
	names = append(names, name)
	for len(names) > keep {
		if err := l.T.Remove(ctx, transport.Join(l.Dir, names[0])); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		names = names[1:]
	}
	return nil
}

// AppendLog acrescenta uma linha JSON ao deploys.log e mantém só as últimas 200.
func AppendLog(ctx context.Context, l Location, line any) error {
	b, err := json.Marshal(line)
	if err != nil {
		return err
	}
	if err := l.T.Mkdir(ctx, l.Dir); err != nil {
		return err
	}
	var lines []string
	old, err := readAll(ctx, l, logName)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, s := range strings.Split(string(old), "\n") {
		if s != "" {
			lines = append(lines, s)
		}
	}
	lines = append(lines, string(b))
	if len(lines) > logKeep {
		lines = lines[len(lines)-logKeep:]
	}
	out := strings.Join(lines, "\n") + "\n"
	return l.T.Write(ctx, transport.Join(l.Dir, logName), strings.NewReader(out), 0o600)
}
