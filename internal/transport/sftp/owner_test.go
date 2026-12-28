package sftp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	psftp "github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

// owned conecta num servidor InMem que anota os Setstat de dono e devolve o transporte como Owner.
func owned(t *testing.T, o srvOpts) (transport.Transport, transport.Owner, *[][2]uint32) {
	t.Helper()
	var mu sync.Mutex
	sent := &[][2]uint32{}
	if o.onCmd == nil {
		o.onCmd = func(r *psftp.Request) error {
			if r.Method == "Setstat" && r.AttrFlags().UidGid {
				mu.Lock()
				defer mu.Unlock()
				*sent = append(*sent, [2]uint32{r.Attributes().UID, r.Attributes().GID})
			}
			return nil
		}
	}
	tr, _ := passwordTransport(t, o)
	t.Cleanup(func() { tr.Close() })
	ow, ok := tr.(transport.Owner)
	if !ok {
		t.Fatal("o sftp não implementa transport.Owner")
	}
	return tr, ow, sent
}

// Sem shell (o servidor recusa o exec), o setstat exige os dois números: o -1 é completado com o dono atual.
// Um link nunca é seguido.
func TestChownFillsCurrentOwner(t *testing.T) {
	tr, o, sent := owned(t, srvOpts{})
	if err := tr.Write(bg, "/d", strings.NewReader("x"), 0); err != nil {
		t.Fatal(err)
	}
	cur, err := tr.Stat(bg, "/d")
	if err != nil || !cur.HasOwner {
		t.Fatal(cur, err)
	}
	for _, c := range [][2]int{{-1, 7}, {8, -1}} {
		if err := o.Chown(bg, "/", "d", c[0], c[1]); err != nil {
			t.Fatal(err)
		}
	}
	want := [][2]uint32{{uint32(cur.UID), 7}, {8, uint32(cur.GID)}}
	if !slices.Equal(*sent, want) {
		t.Errorf("enviado %v, queria %v", *sent, want)
	}
	if err := tr.(transport.Linker).Link(bg, "/d", "/l"); err != nil {
		t.Fatal(err)
	}
	if err := o.Chown(bg, "/", "l", 1, 1); err == nil || len(*sent) != 2 {
		t.Errorf("link seguido: %v %v", err, *sent)
	}
	if err := o.Chown(bg, "/", "nao-existe", 1, 1); err == nil {
		t.Error("ausente sem erro")
	}
}

// Quem só faz sftp responde sem a marca: vale o jeito antigo, e a pergunta não se repete.
func TestChownWithoutShellAsksOnce(t *testing.T) {
	asked := 0
	tr, o, sent := owned(t, srvOpts{onExec: func(_ string, out io.Writer) int {
		asked++
		io.WriteString(out, "This service allows sftp connections only.\n")
		return 1
	}})
	if err := tr.Write(bg, "/d", strings.NewReader("x"), 0); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := o.Chown(bg, "/", "d", 3, 4); err != nil {
			t.Fatal(err)
		}
	}
	if asked != 1 || !slices.Equal(*sent, [][2]uint32{{3, 4}, {3, 4}}) {
		t.Errorf("%d perguntas, %v", asked, *sent)
	}
}

// Sem a marca, só a saída 0 ou 1 (nologin, /bin/false) diz que não há shell; o resto é falha do item.
func TestChownOtherExitIsAnError(t *testing.T) {
	for _, exit := range []int{126, 254} {
		asked := 0
		tr, o, sent := owned(t, srvOpts{onExec: func(string, io.Writer) int { asked++; return exit }})
		if err := tr.Write(bg, "/d", strings.NewReader("x"), 0); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := o.Chown(bg, "/", "d", 3, 4); err == nil || !strings.Contains(err.Error(), strconv.Itoa(exit)) {
				t.Error(exit, err)
			}
		}
		if asked != 2 || len(*sent) != 0 {
			t.Error(exit, asked, *sent)
		}
	}
}

// Sessão recusada por proibição é servidor sem comandos; por outro motivo é erro.
func TestChownSessionRefused(t *testing.T) {
	for reason, fallback := range map[ssh.RejectionReason]bool{ssh.Prohibited: true, ssh.ResourceShortage: false} {
		tr, o, sent := owned(t, srvOpts{refuse: reason})
		if err := tr.Write(bg, "/d", strings.NewReader("x"), 0); err != nil {
			t.Fatal(err)
		}
		err := o.Chown(bg, "/", "d", 3, 4)
		if (err == nil) != fallback || (len(*sent) == 1) != fallback {
			t.Error(reason, err, *sent)
		}
	}
}

// Em csh e tcsh, quebra de linha e "!" não passam intactos ao sh -c.
func TestChownCommandSurvivesCsh(t *testing.T) {
	var got string
	_, o, _ := owned(t, srvOpts{onExec: func(cmd string, _ io.Writer) int { got = cmd; return 1 }})
	o.Chown(bg, "/", "a", 1, 1)
	if got == "" || strings.ContainsAny(got, "\r\n!") {
		t.Errorf("%q", got)
	}
}

// shServer roda o exec num sh de verdade, com um chown falso no PATH que anota a pasta e os argumentos.
func shServer(t *testing.T) (o transport.Owner, root string, calls func() []string, sent *[][2]uint32) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sem sh")
	}
	tmp := t.TempDir()
	if err := os.Symlink("x", filepath.Join(tmp, "l")); err != nil {
		t.Skipf("sem permissão para criar links: %v", err)
	}
	log := filepath.Join(tmp, "log")
	bin := filepath.Join(tmp, "bin")
	root = filepath.Join(tmp, "root")
	for p, s := range map[string]string{
		filepath.Join(bin, "chown"): "#!/bin/sh\nif [ -n \"$REFUSE\" ]; then echo 'chown: changing ownership: Operation not permitted' >&2; exit 1; fi\n" +
			"d=$(pwd -P)\necho \"${d##*/}|$*\" >> \"$LOG\"\n",
		filepath.Join(root, "a b", "$(x)'q", "-n.txt"): "",
		filepath.Join(root, "a b", "no"):               "",
		filepath.Join(tmp, "fora", "no"):               "",
		filepath.Join(tmp, "fora", "shadow"):           "",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_, o, sent = owned(t, srvOpts{onExec: func(cmd string, out io.Writer) int {
		// o PATH é posto já dentro do sh: o bin/sh.exe do Git põe as pastas dele na frente do que herda
		c := exec.Command(sh, "-c", `PATH="$(cd bin && pwd):$PATH"; export PATH; `+cmd)
		c.Dir = tmp
		c.Env = append(os.Environ(), "LOG="+filepath.ToSlash(log))
		c.Stdout, c.Stderr = out, out.(ssh.Channel).Stderr()
		var ee *exec.ExitError
		if err := c.Run(); errors.As(err, &ee) {
			return ee.ExitCode()
		} else if err != nil {
			return 127
		}
		return 0
	}})
	calls = func() []string {
		b, _ := os.ReadFile(log)
		os.Remove(log)
		return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	}
	return o, filepath.ToSlash(root), calls, sent
}

func TestChownShell(t *testing.T) {
	o, root, calls, sent := shServer(t)
	if err := o.Chown(bg, root, "a b/$(x)'q/-n.txt", 3, 4); err != nil {
		t.Fatal(err)
	}
	if got := calls(); !slices.Equal(got, []string{"$(x)'q|-h -- 3:4 ./-n.txt"}) {
		t.Errorf("%q", got)
	}
	// a raiz pode ser um link, como public_html
	if err := os.Symlink(root, root+"-link"); err != nil {
		t.Fatal(err)
	}
	if err := o.Chown(bg, root+"-link", "a b", -1, 4); err != nil {
		t.Fatal(err)
	}
	if got := calls(); !slices.Equal(got, []string{"root|-h -- :4 ./a b"}) {
		t.Errorf("%q", got)
	}
	fora := filepath.Join(filepath.Dir(filepath.FromSlash(root)), "fora")
	at := func(p string) string { return filepath.Join(filepath.FromSlash(root), "a b", p) }
	// o item trocado por um link
	if err := errors.Join(os.Remove(at("no")), os.Symlink(filepath.Join(fora, "shadow"), at("no"))); err != nil {
		t.Fatal(err)
	}
	if err := o.Chown(bg, root, "a b/no", 3, 4); err == nil || !strings.Contains(err.Error(), "link") {
		t.Errorf("item: %v", err)
	}
	// uma pasta do meio trocada por um link para fora
	if err := errors.Join(os.Rename(at(""), at("")+".old"), os.Symlink(fora, at(""))); err != nil {
		t.Fatal(err)
	}
	if err := o.Chown(bg, root, "a b/shadow", 3, 4); err == nil || !strings.Contains(err.Error(), "link") {
		t.Errorf("meio: %v", err)
	}
	if got := calls(); !slices.Equal(got, []string{""}) {
		t.Errorf("o alvo mudou: %q", got)
	}
	if len(*sent) != 0 {
		t.Errorf("caiu para o setstat: %v", *sent)
	}
}

// Depois da marca não há volta: quem ataca provocaria a queda.
func TestChownShellRefusalDoesNotFallBack(t *testing.T) {
	t.Setenv("REFUSE", "1")
	o, root, _, sent := shServer(t)
	err := o.Chown(bg, root, "a b/no", 3, 4)
	if !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), "Operation not permitted") {
		t.Error(err)
	}
	if err := o.Chown(bg, root, "nao/existe", 3, 4); err == nil {
		t.Error("ausente sem erro")
	}
	if len(*sent) != 0 {
		t.Errorf("caiu para o setstat: %v", *sent)
	}
}

// wire traduz os pacotes de dono, modo e renomeação.
type wire struct {
	mu  sync.Mutex
	ops []string
}

func (w *wire) on(p []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	str := func(b []byte) (string, []byte) {
		n := binary.BigEndian.Uint32(b)
		return string(b[4 : 4+n]), b[4+n:]
	}
	switch p[0] {
	case 9, 10: // SETSTAT, FSETSTAT
		_, rest := str(p[5:])
		flags := binary.BigEndian.Uint32(rest)
		rest = rest[4:]
		name := map[byte]string{9: "setstat", 10: "fsetstat"}[p[0]]
		if flags&2 != 0 {
			name += " uid=" + strconv.Itoa(int(binary.BigEndian.Uint32(rest))) + ":" + strconv.Itoa(int(binary.BigEndian.Uint32(rest[4:])))
			rest = rest[8:]
		}
		if flags&4 != 0 {
			name += " mode=" + strconv.FormatUint(uint64(binary.BigEndian.Uint32(rest)&0o7777), 8)
		}
		w.ops = append(w.ops, name)
	case 18:
		w.ops = append(w.ops, "rename")
	case 200:
		if ext, _ := str(p[5:]); ext == posixRenameX {
			w.ops = append(w.ops, "rename")
		}
	}
}

// Dono e modo vão no temporário aberto, antes do rename, e nada pelo caminho.
func TestWriteAsUsesHandle(t *testing.T) {
	w := &wire{}
	tr, o, _ := owned(t, srvOpts{onPacket: w.on})
	refused, err := o.WriteAs(bg, "/", "s", strings.NewReader("x"), 0o4755, 3, 4)
	if refused != nil || err != nil {
		t.Fatal(refused, err)
	}
	if want := []string{"fsetstat mode=600", "fsetstat uid=3:4", "fsetstat mode=4755", "rename"}; !slices.Equal(w.ops, want) {
		t.Errorf("%q", w.ops)
	}
	rc, err := tr.Read(bg, "/s")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(rc); !bytes.Equal(b, []byte("x")) {
		t.Errorf("%q", b)
	}
}

func TestWriteAsRefused(t *testing.T) {
	w := &wire{}
	tr, o, _ := owned(t, srvOpts{onPacket: w.on, onCmd: func(r *psftp.Request) error {
		if r.Method == "Setstat" && r.AttrFlags().UidGid {
			return psftp.ErrSSHFxPermissionDenied
		}
		return nil
	}})
	refused, err := o.WriteAs(bg, "/", "s", strings.NewReader("x"), 0o6755, 3, -1)
	if err != nil || !errors.Is(refused, fs.ErrPermission) {
		t.Fatal(refused, err)
	}
	if len(w.ops) != 4 || w.ops[2] != "fsetstat mode=755" || w.ops[3] != "rename" {
		t.Errorf("%q", w.ops)
	}
	if _, err := tr.Stat(bg, "/s"); err != nil {
		t.Error("o envio se perdeu:", err)
	}
}
