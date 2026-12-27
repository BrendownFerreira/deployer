package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// ownFake é o fakeRunner com donos e modos em memória, como num servidor Linux. O login é 1000:1000.
type ownFake struct {
	confined []string
	*fakeRunner
	mu     sync.Mutex
	owners map[string][2]int
	modes  map[string]uint32
	ops    []string // "chown <rel>" e "chmod <rel>", na ordem
	deny   string   // Chown de um caminho com este sufixo é recusado
	runErr error
}

func (f *ownFake) Caps() transport.Caps {
	c := f.fakeRunner.Caps()
	c.Chmod = true
	return c
}

func (f *ownFake) Run(ctx context.Context, cmd string, stdout, stderr io.Writer) (int, error) {
	if f.runErr != nil {
		return -1, f.runErr
	}
	return f.fakeRunner.Run(ctx, cmd, stdout, stderr)
}

func (f *ownFake) fill(p string, i *transport.Info) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.owners[p]
	if !ok {
		o = [2]int{1000, 1000}
	}
	m, ok := f.modes[p]
	if !ok {
		m = 0o644
		if i.Dir {
			m = 0o755
		}
	}
	i.UID, i.GID, i.HasOwner, i.Mode, i.HasMode = o[0], o[1], true, m, true
}

func (f *ownFake) List(ctx context.Context, root string, prune func(string, bool) bool) ([]transport.Info, error) {
	l, err := f.fakeRunner.List(ctx, root, prune)
	for k := range l {
		f.fill(transport.Join(root, l[k].Path), &l[k])
	}
	return l, err
}

func (f *ownFake) Stat(ctx context.Context, p string) (transport.Info, error) {
	i, err := f.fakeRunner.Stat(ctx, p)
	if err == nil {
		f.fill(p, &i)
	}
	return i, err
}

// Write grava um temporário e renomeia: o arquivo volta a ser do login, com o modo pedido.
func (f *ownFake) Write(ctx context.Context, p string, r io.Reader, mode uint32) error {
	err := f.fakeRunner.Write(ctx, p, r, mode)
	if err == nil {
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.owners, p)
		delete(f.modes, p)
		if mode != 0 {
			f.modes[p] = mode
		}
	}
	return err
}

func (f *ownFake) Chmod(_ context.Context, p string, mode uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.modes[p] = mode
	f.ops = append(f.ops, "chmod "+f.rel(p))
	return nil
}

// WriteAs é o Write com a troca no arquivo ainda aberto: recusada, ele fica sem setuid e setgid.
func (f *ownFake) WriteAs(ctx context.Context, root, rel string, r io.Reader, mode uint32, uid, gid int) (refused, err error) {
	p := transport.Join(root, rel)
	if f.deny != "" && strings.HasSuffix(p, f.deny) {
		return fmt.Errorf("chown %s: %w", f.rel(p), fs.ErrPermission), f.Write(ctx, p, r, mode&^0o6000)
	}
	if err := f.Write(ctx, p, r, mode&^0o6000); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.owners[p] = login(uid, gid, [2]int{1000, 1000})
	if mode != 0 {
		f.modes[p] = mode
	}
	f.ops = append(f.ops, "writeas "+f.rel(p))
	return nil, nil
}

// ChmodIn é o Chmod que não segue link; confined anota quem passou por ele.
func (f *ownFake) ChmodIn(ctx context.Context, root, rel string, mode uint32) error {
	f.confined = append(f.confined, rel)
	return f.Chmod(ctx, transport.Join(root, rel), mode)
}

// login é o dono o depois de trocar o que uid e gid pedem.
func login(uid, gid int, o [2]int) [2]int {
	if uid >= 0 {
		o[0] = uid
	}
	if gid >= 0 {
		o[1] = gid
	}
	return o
}

// Chown apaga setuid e setgid do que não é pasta, como o Linux faz.
func (f *ownFake) Chown(ctx context.Context, root, rel string, uid, gid int) error {
	p := transport.Join(root, rel)
	i, err := f.fakeRunner.Stat(ctx, p)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deny != "" && strings.HasSuffix(p, f.deny) {
		return fmt.Errorf("chown %s: %w", f.rel(p), fs.ErrPermission)
	}
	o, ok := f.owners[p]
	if !ok {
		o = [2]int{1000, 1000}
	}
	f.owners[p] = login(uid, gid, o)
	if m, ok := f.modes[p]; ok && !i.Dir {
		f.modes[p] = m &^ 0o6000
	}
	f.ops = append(f.ops, "chown "+f.rel(p))
	return nil
}

func (f *ownFake) rel(p string) string { return strings.TrimPrefix(p, f.dst+"/") }

type ownFx struct {
	*multi
	o *ownFake
}

// ownerFx é o multiFx só com o projeto a (e sub/b.txt), com root nas permissions da raiz e perms no projeto.
func ownerFx(t *testing.T, root string, a obj) ownFx {
	t.Helper()
	x := multiFx(t, func(p map[string]obj, _ map[string]any) {
		delete(p, "b")
		delete(p, "c")
		for k, v := range a {
			p["a"][k] = v
		}
	})
	write(t, filepath.Join(x.root, "a", "sub", "b.txt"), "b")
	if root != "" {
		b, err := os.ReadFile(x.cfg)
		if err != nil {
			t.Fatal(err)
		}
		write(t, x.cfg, `{"permissions":`+root+`,`+string(b[1:]))
		trustCfg(t, x.cfg)
	}
	x.fk.out = map[string]string{
		"id -u 'deploy'": "1000\n", "getent group 'staff'": "staff:x:50:\n", "getent group 'www-data'": "www-data:x:33:\n",
	}
	o := &ownFake{fakeRunner: x.fk, owners: map[string][2]int{}, modes: map[string]uint32{}}
	x.env = Env{Connect: func(context.Context, *config.Target, bool) (transport.Transport, error) { return o, nil }}
	return ownFx{x, o}
}

func (x ownFx) path(p string) string { return x.dst + "/a/" + p }

func (x ownFx) want(t *testing.T, p string, uid, gid int) {
	t.Helper()
	i, err := x.o.Stat(context.Background(), x.path(p))
	if err != nil || i.UID != uid || i.GID != gid {
		t.Errorf("%s: %d:%d %v, queria %d:%d", p, i.UID, i.GID, err, uid, gid)
	}
}

// send faz um push --json e devolve o projeto a, a lista "caminho dono" do plano e o stderr.
func (x ownFx) send(t *testing.T, want int) (p map[string]any, owners []string, errs string) {
	t.Helper()
	code, out, errs := runHk(t, x.env, "push", "--yes", "--json", "-c", x.cfg)
	if code != want {
		t.Fatalf("saída %d, queria %d: %s\n%s", code, want, errs, out)
	}
	_, m := projs(t, out)
	if m[0]["plan"] == nil {
		return m[0], nil, errs
	}
	return m[0], fileList(t, m[0], "owner", "path", "owner"), errs
}

const rootOwner = `{"owner":{"*":"deploy:staff"}}`

var aOwner = obj{"permissions": obj{"owner": obj{"*.txt": ":www-data"}}}

func TestOwnerOnlyDifferences(t *testing.T) {
	x := ownerFx(t, rootOwner, aOwner)
	code, out, errs := runHk(t, x.env, "plan", "-c", x.cfg)
	if code != 0 || !strings.Contains(out, "Dono (3):\n  ~ a.txt → deploy:www-data\n  ~ sub → deploy:staff\n  ~ sub/b.txt → deploy:www-data\n") || len(x.o.ops) != 0 {
		t.Fatalf("%d %s %s %v", code, out, errs, x.o.ops)
	}
	x.fk.cmds = nil
	_, owners, _ := x.send(t, 0)
	if !slices.Equal(owners, []string{"a.txt deploy:www-data", "sub deploy:staff", "sub/b.txt deploy:www-data"}) {
		t.Fatal(owners)
	}
	x.want(t, "a.txt", 1000, 33)
	x.want(t, "sub", 1000, 50)
	x.want(t, "sub/b.txt", 1000, 33)
	if len(x.fk.cmds) != 3 {
		t.Errorf("um comando por nome: %q", x.fk.cmds)
	}
	x.o.ops = nil
	p, owners, _ := x.send(t, 0)
	if len(owners) != 0 || len(x.o.ops) != 0 || len(p["result"].(map[string]any)["uploaded"].([]any)) != 0 {
		t.Fatal(owners, x.o.ops, p["result"])
	}
	x.o.owners[x.path("a.txt")] = [2]int{0, 33}
	p, owners, _ = x.send(t, 0)
	plan, res := p["plan"].(map[string]any), p["result"].(map[string]any)
	if !slices.Equal(owners, []string{"a.txt deploy:www-data"}) || len(plan["drift"].([]any))+len(res["uploaded"].([]any)) != 0 || !slices.Equal(x.o.ops, []string{"chown a/a.txt"}) {
		t.Fatal(owners, plan, x.o.ops)
	}
	x.want(t, "a.txt", 1000, 33)
}

// Arquivo reenviado volta a ser do login, mesmo que o dono no destino já estivesse certo.
func TestOwnerAfterResend(t *testing.T) {
	x := ownerFx(t, "", aOwner)
	x.send(t, 0)
	write(t, filepath.Join(x.root, "a", "a.txt"), "outro conteudo")
	_, owners, _ := x.send(t, 0)
	if !slices.Equal(owners, []string{"a.txt :www-data"}) {
		t.Fatal(owners)
	}
	x.want(t, "a.txt", 1000, 33)
}

func TestOwnerUnknownName(t *testing.T) {
	x := ownerFx(t, "", obj{"permissions": obj{"owner": obj{"sub/b.txt": "ghost"}}, "hooks": hk("remote", "before", "antes")})
	x.fk.codes["id -u 'ghost'"] = 1
	for _, cmd := range [][]string{{"plan"}, {"push", "--yes"}} {
		code, _, errs := runHk(t, x.env, append(cmd, "-c", x.cfg)...)
		if code != 2 || !strings.Contains(errs, "ghost") || !strings.Contains(errs, "permissions.owner") || x.has("a") {
			t.Errorf("%v: %d %s", cmd, code, errs)
		}
	}
	if slices.ContainsFunc(x.fk.cmds, func(c string) bool { return strings.HasSuffix(c, "antes") }) || len(x.locks()) != 0 {
		t.Errorf("%q %v", x.fk.cmds, x.locks())
	}
}

func TestOwnerNameIsQuoted(t *testing.T) {
	x := ownerFx(t, "", obj{"permissions": obj{"owner": obj{"a.txt": "x';id;'"}}})
	x.fk.codes["id -u"] = 1
	x.send(t, 2)
	if want := `id -u 'x'\'';id;'\'''`; !slices.Equal(x.fk.cmds, []string{want}) {
		t.Errorf("%q", x.fk.cmds)
	}
}

func TestOwnerNumbersRunNothing(t *testing.T) {
	x := ownerFx(t, "", obj{"permissions": obj{"owner": obj{"a.txt": "33:44"}}})
	x.send(t, 0)
	x.want(t, "a.txt", 33, 44)
	if len(x.fk.cmds) != 0 {
		t.Errorf("%q", x.fk.cmds)
	}
}

// noRunner troca o dono, mas não executa comandos.
type noRunner struct {
	transport.Transport
	transport.Owner
}

func TestOwnerNameNeedsCommands(t *testing.T) {
	x := ownerFx(t, "", aOwner)
	x.env = Env{Connect: func(context.Context, *config.Target, bool) (transport.Transport, error) {
		return noRunner{x.o, x.o}, nil
	}}
	code, _, errs := runHk(t, x.env, "push", "--yes", "-c", x.cfg)
	if code != 2 || !strings.Contains(errs, "números") || x.has("a") {
		t.Errorf("%d %s", code, errs)
	}
}

func TestOwnerBadAnswerAndTransportFailure(t *testing.T) {
	x := ownerFx(t, "", aOwner)
	x.fk.out = map[string]string{"getent": "This service allows sftp connections only.\n"}
	if code, _, errs := runHk(t, x.env, "push", "--yes", "-c", x.cfg); code != 2 || !strings.Contains(errs, "números") || x.has("a") {
		t.Errorf("resposta sem número: %d %s", code, errs)
	}
	x.o.runErr = errors.New("conexão perdida")
	if code, _, errs := runHk(t, x.env, "push", "--yes", "-c", x.cfg); code != 1 || !strings.Contains(errs, "conexão perdida") || x.has("a") {
		t.Errorf("transporte: %d %s", code, errs)
	}
}

func TestOwnerKeepsSpecialBits(t *testing.T) {
	x := ownerFx(t, "", obj{"folders": obj{"up": "2775"}, "permissions": obj{"rules": obj{"a.txt": "4755"}, "owner": obj{"a.txt": ":33", "up": ":33"}}})
	check := func() {
		t.Helper()
		if x.o.modes[x.path("a.txt")] != 0o4755 || x.o.modes[x.path("up")] != 0o2775 {
			t.Errorf("a.txt %o, up %o; %v", x.o.modes[x.path("a.txt")], x.o.modes[x.path("up")], x.o.ops)
		}
		x.want(t, "a.txt", 1000, 33)
		x.want(t, "up", 1000, 33)
		if slices.Contains(x.o.ops, "chmod a/a.txt") || slices.Contains(x.o.ops, "chown a/a.txt") {
			t.Errorf("setuid mexido pelo caminho: %v", x.o.ops)
		}
	}
	x.send(t, 0)
	check()
	// a pasta recebe o modo antes de ser entregue
	if i, j := slices.Index(x.o.ops, "chmod a/up"), slices.Index(x.o.ops, "chown a/up"); i < 0 || j < i {
		t.Errorf("chmod da pasta antes do chown: %v", x.o.ops)
	}
	clear(x.o.owners) // só o dono difere: o setuid que já existe não volta pelo caminho, e o arquivo é reenviado
	x.o.ops = nil
	p, owners, _ := x.send(t, 0)
	plan := p["plan"].(map[string]any)
	if len(plan["chmod"].([]any)) != 0 || len(plan["drift"].([]any)) != 0 || len(owners) != 2 || !slices.Equal(plan["upload"].([]any), []any{"a.txt"}) {
		t.Fatal(plan, owners)
	}
	check()
}

// Modo do setuid mudado à mão e dono errado: o reenvio dá os dois, sem chmod pelo caminho.
func TestOwnerResendsInsteadOfChmod(t *testing.T) {
	x := ownerFx(t, "", obj{"permissions": obj{"rules": obj{"a.txt": "4755"}, "owner": obj{"a.txt": "33"}}})
	x.send(t, 0)
	clear(x.o.owners)
	x.o.modes[x.path("a.txt")] = 0o755
	p, _, _ := x.send(t, 0)
	if plan := p["plan"].(map[string]any); len(plan["chmod"].([]any)) != 0 || !slices.Equal(plan["upload"].([]any), []any{"a.txt"}) {
		t.Error(plan)
	}
}

// Só o modo difere num setuid com regra de dono: o reenvio, e não um chmod pelo caminho.
func TestOwnerResendsOnModeOnly(t *testing.T) {
	x := ownerFx(t, "", obj{"permissions": obj{"rules": obj{"a.txt": "4755"}, "owner": obj{"a.txt": "33"}}})
	x.send(t, 0)
	x.o.modes[x.path("a.txt")] = 0o755
	x.o.ops = nil
	p, owners, _ := x.send(t, 0)
	plan := p["plan"].(map[string]any)
	if len(plan["chmod"].([]any)) != 0 || !slices.Equal(plan["upload"].([]any), []any{"a.txt"}) || !slices.Equal(plan["drift"].([]any), []any{"a.txt"}) || !slices.Equal(owners, []string{"a.txt 33"}) {
		t.Error(plan, owners)
	}
	if slices.Contains(x.o.ops, "chmod a/a.txt") {
		t.Error(x.o.ops)
	}
}

// Todos os modos entram antes de qualquer troca: depois de entregue a pasta, nada dentro dela é mexido pelo caminho.
func TestOwnerChmodsBeforeAnyChown(t *testing.T) {
	x := ownerFx(t, "", obj{"permissions": obj{"owner": obj{"sub": ":33"}}})
	x.send(t, 0)
	clear(x.o.owners)
	x.o.modes[x.path("sub/b.txt")] = 0o600
	x.o.ops = nil
	x.send(t, 0)
	if i, j := slices.Index(x.o.ops, "chmod a/sub/b.txt"), slices.Index(x.o.ops, "chown a/sub"); i < 0 || j < i {
		t.Error(x.o.ops)
	}
}

// Só com regra de dono o chmod do que já existe deixa de ir pelo caminho.
func TestOwnerChmodConfined(t *testing.T) {
	for _, c := range []struct {
		perms obj
		want  []string
	}{{obj{"owner": obj{"sub": ":33"}}, []string{"a.txt"}}, {obj{}, nil}} {
		x := ownerFx(t, "", obj{"permissions": c.perms})
		x.send(t, 0)
		x.o.modes[x.path("a.txt")] = 0o600
		x.o.confined = nil
		x.send(t, 0)
		if !slices.Equal(x.o.confined, c.want) || x.o.modes[x.path("a.txt")] != 0o644 {
			t.Error(c.perms, x.o.confined, x.o.ops)
		}
	}
}

// Dos filhos para os pais: nenhuma pasta é entregue antes do que está dentro dela. O plano segue alfabético.
func TestOwnerChildrenFirst(t *testing.T) {
	x := ownerFx(t, "", obj{"folders": obj{"d": "755", "d/e": "755", "d/e/f": "755"}, "permissions": obj{"owner": obj{"d": "33", "d/e": "33", "d/e/f": "33"}}})
	_, owners, _ := x.send(t, 0)
	if !slices.Equal(owners, []string{"d 33", "d/e 33", "d/e/f 33"}) {
		t.Error(owners)
	}
	got := slices.DeleteFunc(slices.Clone(x.o.ops), func(s string) bool { return !strings.HasPrefix(s, "chown ") })
	if !slices.Equal(got, []string{"chown a/d/e/f", "chown a/d/e", "chown a/d"}) {
		t.Error(got)
	}
}

func TestOwnerRefused(t *testing.T) {
	x := ownerFx(t, "", aOwner)
	x.o.deny = "a/a.txt"
	p, _, errs := x.send(t, 1)
	res := p["result"].(map[string]any)
	f := res["failed"].([]any)
	if len(f) != 1 || f[0].(map[string]any)["path"] != "a.txt" || f[0].(map[string]any)["op"] != "chown" || !strings.Contains(f[0].(map[string]any)["error"].(string), "root") {
		t.Fatal(f, errs)
	}
	x.want(t, "sub/b.txt", 1000, 33)
	if !x.has("a/a.txt") || len(res["uploaded"].([]any)) != 2 {
		t.Error(res)
	}
	x.o.deny = ""
	p, owners, _ := x.send(t, 0)
	if !slices.Equal(owners, []string{"a.txt :www-data"}) || len(p["result"].(map[string]any)["uploaded"].([]any)) != 0 {
		t.Fatal(owners, p["result"])
	}
	x.want(t, "a.txt", 1000, 33)
}

func TestOwnerLeavesKeptAndExcluded(t *testing.T) {
	x := ownerFx(t, "", obj{
		"exclude":     []string{"/conf/", "/skip.txt"},
		"send_as":     obj{"env.prod": obj{"to": "conf/.env", "if_exists": "keep"}},
		"folders":     obj{"up": obj{"mode": "2775", "if_exists": "keep"}},
		"permissions": obj{"owner": obj{"*": "33"}},
	})
	write(t, filepath.Join(x.root, "a", "env.prod"), "PROD")
	write(t, filepath.Join(x.root, "a", "skip.txt"), "daqui")
	for _, p := range []string{"conf/.env", "up/x", "skip.txt"} {
		write(t, filepath.FromSlash(x.path(p)), "de lá")
	}
	_, owners, _ := x.send(t, 0)
	if !slices.Equal(owners, []string{"a.txt 33", "sub 33", "sub/b.txt 33"}) {
		t.Fatal(owners)
	}
	for _, p := range []string{"conf", "conf/.env", "up", "up/x", "skip.txt"} {
		x.want(t, p, 1000, 1000)
	}
}

func TestOwnerDoesNotFollowLinks(t *testing.T) {
	x := ownerFx(t, "", obj{"permissions": obj{"owner": obj{"*": "33"}}})
	other := t.TempDir()
	if err := os.MkdirAll(filepath.FromSlash(x.path("")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.FromSlash(x.path("sub"))); err != nil {
		t.Skipf("sem permissão para criar links: %v", err)
	}
	_, owners, _ := x.send(t, 0)
	if !slices.Equal(owners, []string{"a.txt 33"}) {
		t.Error(owners)
	}
}

func TestOwnerTrustSummary(t *testing.T) {
	x := ownerFx(t, rootOwner, aOwner)
	code, out, errs := runHk(t, x.env, "trust", "-c", x.cfg)
	if !strings.Contains(out, "  owner: * → deploy:staff\n  owner: *.txt → :www-data\n") {
		t.Errorf("%d %s %s", code, out, errs)
	}
}

// O nome de uma regra que hoje não casa com nada também é conferido: o erro de digitação não pode passar calado.
func TestOwnerUnusedRuleIsChecked(t *testing.T) {
	for _, c := range []struct {
		root string
		a    obj
	}{
		{"", obj{"permissions": obj{"owner": obj{"nada/**": "ghost"}}}},
		{`{"owner":{"nada/**":":ghost"}}`, nil},
	} {
		x := ownerFx(t, c.root, c.a)
		x.fk.codes["'ghost'"] = 2
		if code, _, errs := runHk(t, x.env, "push", "--yes", "-c", x.cfg); code != 2 || !strings.Contains(errs, "ghost") || x.has("a") {
			t.Errorf("%q: %d %s", c.root, code, errs)
		}
	}
}

// A recusa da troca não segura links nem exclusões; o push falha, e o after e o próximo projeto não rodam.
func TestOwnerRefusalKeepsLinksAndDeletes(t *testing.T) {
	m := linksFx(t, obj{"public_html": "public"}, func(p map[string]obj, _ map[string]any) {
		p["a"]["permissions"] = obj{"owner": obj{"a.txt": "0"}}
		p["a"]["hooks"] = hk("remote", "after", "depois-a")
		delete(p, "b")
	})
	write(t, filepath.Join(m.root, "a", "old.txt"), "old")
	o := &ownFake{fakeRunner: m.fk, owners: map[string][2]int{}, modes: map[string]uint32{}, deny: "a/a.txt"}
	m.env = Env{Connect: func(context.Context, *config.Target, bool) (transport.Transport, error) { return o, nil }}
	push := func() map[string]any {
		t.Helper()
		code, out, errs := runHk(t, m.env, "push", "--yes", "--json", "-c", m.cfg)
		l, pm := projs(t, out)
		if code != 1 || !slices.Equal(l, []string{"a>s failed", "c>s not_started"}) || len(m.fk.cmds) != 0 {
			t.Fatalf("%d %v %q %s", code, l, m.fk.cmds, errs)
		}
		return pm[0]
	}
	p := push()
	if f := p["result"].(map[string]any)["failed"].([]any); len(f) != 1 {
		t.Error(f)
	}
	m.wantLink(t, "public_html", "public")
	if err := os.Remove(filepath.Join(m.root, "a", "old.txt")); err != nil {
		t.Fatal(err)
	}
	p = push()
	if m.has("a/old.txt") || len(p["warnings"].([]any)) != 0 {
		t.Error("exclusão adiada", p["warnings"])
	}
}

// A pasta-pai que o push criou e não conseguiu trocar é tentada de novo, embora a origem não a tenha.
func TestOwnerNewParentFolderRetries(t *testing.T) {
	x := ownerFx(t, "", obj{"folders": obj{"storage/app": "2775"}, "permissions": obj{"owner": obj{"storage": ":33"}}})
	x.o.deny = "a/storage"
	x.send(t, 1)
	x.send(t, 1)
	x.o.deny = ""
	_, owners, _ := x.send(t, 0)
	if !slices.Contains(owners, "storage :33") {
		t.Fatal(owners)
	}
	x.want(t, "storage", 1000, 33)
}

var keepUp = obj{"folders": obj{"up": obj{"mode": "2775", "if_exists": "keep"}}, "permissions": obj{"owner": obj{"up": ":33"}}}

// A pasta keep criada e recusada é tentada até dar certo; depois disso, fica como está.
func TestOwnerNewKeepFolderRetries(t *testing.T) {
	x := ownerFx(t, "", keepUp)
	x.o.deny = "a/up"
	x.send(t, 1)
	x.send(t, 1)
	x.o.deny = ""
	_, owners, _ := x.send(t, 0)
	if !slices.Equal(owners, []string{"up :33"}) {
		t.Fatal(owners)
	}
	x.want(t, "up", 1000, 33)
	x.o.owners[x.path("up")] = [2]int{7, 7}
	if _, owners, _ = x.send(t, 0); len(owners) != 0 {
		t.Error(owners)
	}
}

// Trocada à mão depois da recusa, a troca deixa de estar pendente.
func TestOwnerPendingClearsWhenFixedByHand(t *testing.T) {
	x := ownerFx(t, "", keepUp)
	x.o.deny = "a/up"
	x.send(t, 1)
	x.o.owners[x.path("up")] = [2]int{1000, 33}
	x.send(t, 0)
	x.o.owners[x.path("up")] = [2]int{7, 7}
	if _, owners, _ := x.send(t, 0); len(owners) != 0 {
		t.Error(owners)
	}
}

// A pasta keep que o histórico já conhecia, apagada no servidor e recriada, também é tentada de novo.
func TestOwnerRecreatedKeepFolderRetries(t *testing.T) {
	x := ownerFx(t, "", keepUp)
	x.send(t, 0)
	if err := os.Remove(filepath.FromSlash(x.path("up"))); err != nil {
		t.Fatal(err)
	}
	delete(x.o.owners, x.path("up"))
	delete(x.o.modes, x.path("up"))
	x.o.deny = "a/up"
	x.send(t, 1)
	x.o.deny = ""
	_, owners, _ := x.send(t, 0)
	if !slices.Equal(owners, []string{"up :33"}) {
		t.Fatal(owners)
	}
	x.want(t, "up", 1000, 33)
}

// setuid e setgid de arquivo nunca ficam no dono errado.
func TestOwnerSpecialBitsOnlyAfterChown(t *testing.T) {
	x := ownerFx(t, "", obj{"permissions": obj{"rules": obj{"a.txt": "4755"}, "owner": obj{"a.txt": "33"}}})
	x.o.deny = "a/a.txt"
	for n := range 2 {
		p, _, _ := x.send(t, 1)
		res := p["result"].(map[string]any)
		if m := x.o.modes[x.path("a.txt")]; m != 0o755 {
			t.Errorf("push %d: modo %o", n+1, m)
		}
		if len(res["failed"].([]any)) != 1 || slices.Contains(res["chmodded"].([]any), any("a.txt")) {
			t.Errorf("push %d: %v", n+1, res)
		}
	}
	x.o.deny = ""
	x.send(t, 0)
	if m := x.o.modes[x.path("a.txt")]; m != 0o4755 {
		t.Errorf("modo %o", m)
	}
	x.want(t, "a.txt", 33, 1000)
}

// 126 e 127 são do shell: o comando não existe ou não roda, e não o nome.
func TestOwnerNoGetent(t *testing.T) {
	for _, code := range []int{126, 127} {
		x := ownerFx(t, "", aOwner)
		x.fk.out = nil
		x.fk.codes["getent"] = code
		got, _, errs := runHk(t, x.env, "plan", "-c", x.cfg)
		if got != 2 || !strings.Contains(errs, "números") || strings.Contains(errs, "não existe") {
			t.Errorf("%d: %d %s", code, got, errs)
		}
	}
}
