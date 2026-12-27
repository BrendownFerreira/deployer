package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os/user"
	"strconv"
	"strings"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/hooks"
	"github.com/BrendownFerreira/deployer/internal/manifest"
	"github.com/BrendownFerreira/deployer/internal/plan"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// owners é o dono que permissions.owner pede para cada item, com os nomes já em número: roda no plano, para um
// nome desconhecido parar antes de qualquer envio.
func (d *deploy) owners() (map[string]plan.Chown, error) {
	out := map[string]plan.Chown{}
	seen := map[string]int{} // um comando por nome
	id := func(kind, name string) (n int, err error) {
		if name == "" {
			return -1, nil
		}
		n, ok := seen[kind+name]
		if !ok {
			if n, err = d.ownerID(kind, name); err == nil {
				seen[kind+name] = n
			}
		}
		return n, err
	}
	for _, p := range []*config.Permissions{d.cfg.Permissions, d.tg.Permissions} { // também a regra que hoje não casa com nada
		if p == nil {
			continue
		}
		for _, r := range p.Owner {
			u, g, _ := strings.Cut(r.Owner, ":")
			if _, err := id("usuário", u); err != nil {
				return nil, err
			}
			if _, err := id("grupo", g); err != nil {
				return nil, err
			}
		}
	}
	prev := map[string]*manifest.Entry{}
	if d.prev != nil {
		prev = d.prev.Index()
	}
	for _, e := range d.entries {
		dir := e.Kind == manifest.Dir
		// pasta que já existe fica como está, a menos que um push não tenha conseguido trocar o dono dela
		if dir && (e.Mode == "" || d.kept[e.Path]) && (prev[e.Path] == nil || !prev[e.Path].Chown) {
			continue
		}
		u, g := d.r.Owner(e.Path, dir)
		if u == "" && g == "" {
			continue
		}
		uid, err := id("usuário", u)
		if err != nil {
			return nil, err
		}
		gid, err := id("grupo", g)
		if err != nil {
			return nil, err
		}
		text := u
		if g != "" {
			text += ":" + g
		}
		out[e.Path] = plan.Chown{Path: e.Path, Owner: text, UID: uid, GID: gid}
	}
	if _, ok := d.t.(transport.Owner); !ok && len(out) > 0 {
		return nil, fmt.Errorf("%w: permissions.owner: este destino não troca o dono", config.ErrConfig)
	}
	return out, nil
}

// ownerRules diz se o projeto tem permissions.owner.
func (d *deploy) ownerRules() bool {
	return d.cfg.Permissions != nil && len(d.cfg.Permissions.Owner) > 0 || d.tg.Permissions != nil && len(d.tg.Permissions.Owner) > 0
}

// ownerID é o número de name, um "usuário" ou "grupo" (kind) do destino.
func (d *deploy) ownerID(kind, name string) (int, error) {
	if n, err := strconv.ParseUint(name, 10, 31); err == nil {
		return int(n), nil
	}
	bad := func(format string) (int, error) {
		return 0, fmt.Errorf("%w: permissions.owner: "+format, config.ErrConfig, kind, name)
	}
	const unknown = "o %s %q não existe no destino (se o servidor não roda comandos, use números)"
	var id string
	if d.tg.Type == "local" {
		var err error
		if kind == "grupo" {
			var g *user.Group
			if g, err = user.LookupGroup(name); err == nil {
				id = g.Gid
			}
		} else {
			var u *user.User
			if u, err = user.Lookup(name); err == nil {
				id = u.Uid
			}
		}
		var noUser user.UnknownUserError
		var noGroup user.UnknownGroupError
		if errors.As(err, &noUser) || errors.As(err, &noGroup) {
			return bad(unknown)
		} else if err != nil {
			return 0, fmt.Errorf("permissions.owner: consultar o %s %q: %w", kind, name, err)
		}
	} else {
		rn, ok := d.t.(transport.Runner)
		if !ok {
			return bad("o servidor não roda comandos para achar o %s %q: use números")
		}
		cmd := "id -u "
		if kind == "grupo" {
			cmd = "getent group "
		}
		var out bytes.Buffer
		exit, err := rn.Run(d.ctx, cmd+hooks.Quote(name), &out, io.Discard) // o nome vem do config e vai para um shell
		if err != nil {
			return 0, fmt.Errorf("permissions.owner: consultar o %s %q: %w", kind, name, err)
		}
		if exit == 126 || exit == 127 { // o shell não achou ou não pôde rodar o comando
			return bad("o servidor não tem como consultar o %s %q: use números")
		}
		if exit != 0 {
			return bad(unknown)
		}
		id = strings.TrimSpace(out.String())
		if kind == "grupo" { // nome:senha:número:membros
			f := strings.Split(id, ":")
			id = ""
			if len(f) > 2 {
				id = f[2]
			}
		}
	}
	n, err := strconv.ParseUint(id, 10, 31)
	if err != nil {
		return bad("o destino não respondeu com o número do %s %q: use números")
	}
	return int(n), nil
}

func ownerPlan(l []plan.Chown) []jsonOwner {
	out := []jsonOwner{}
	for _, c := range l {
		out = append(out, jsonOwner{c.Path, c.Owner})
	}
	return out
}
