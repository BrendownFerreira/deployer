package sftp

import (
	"strings"
	"sync"
	"testing"

	psftp "github.com/pkg/sftp"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

// O setstat do SFTP exige os dois números: o -1 é completado com o dono atual. Um link nunca é seguido.
func TestChownFillsCurrentOwner(t *testing.T) {
	var mu sync.Mutex
	var sent [][2]uint32
	tr, _ := passwordTransport(t, srvOpts{onCmd: func(r *psftp.Request) error {
		if r.Method == "Setstat" && r.AttrFlags().UidGid {
			mu.Lock()
			defer mu.Unlock()
			sent = append(sent, [2]uint32{r.Attributes().UID, r.Attributes().GID})
		}
		return nil
	}})
	defer tr.Close()
	o, ok := tr.(transport.Owner)
	if !ok {
		t.Fatal("o sftp não implementa transport.Owner")
	}
	if err := tr.Write(bg, "/d", strings.NewReader("x"), 0); err != nil {
		t.Fatal(err)
	}
	cur, err := tr.Stat(bg, "/d")
	if err != nil || !cur.HasOwner {
		t.Fatal(cur, err)
	}
	for _, c := range [][2]int{{-1, 7}, {8, -1}} {
		if err := o.Chown(bg, "/d", c[0], c[1]); err != nil {
			t.Fatal(err)
		}
	}
	want := [][2]uint32{{uint32(cur.UID), 7}, {8, uint32(cur.GID)}}
	if len(sent) != 2 || sent[0] != want[0] || sent[1] != want[1] {
		t.Errorf("enviado %v, queria %v", sent, want)
	}
	if err := tr.(transport.Linker).Link(bg, "/d", "/l"); err != nil {
		t.Fatal(err)
	}
	if err := o.Chown(bg, "/l", 1, 1); err == nil || len(sent) != 2 {
		t.Errorf("link seguido: %v %v", err, sent)
	}
	if err := o.Chown(bg, "/nao-existe", 1, 1); err == nil {
		t.Error("ausente sem erro")
	}
}
