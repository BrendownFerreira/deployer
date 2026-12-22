package cli

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// \\?\Volume{guid}\x e C:\x são a mesma pasta com grafias diferentes: comparar texto não basta.
func TestLinkedPathOtherVolumeSpelling(t *testing.T) {
	f, build := extFx(t)
	vol := filepath.VolumeName(build)
	out, err := exec.Command("mountvol", vol+`\`, "/L").Output()
	guid := strings.TrimSpace(string(out))
	if err != nil || !strings.HasPrefix(guid, `\\?\Volume{`) {
		t.Skipf("mountvol: %v %q", err, out)
	}
	parent := filepath.Dir(build)
	linkDir(t, guid+strings.TrimPrefix(parent, vol+`\`), f.dst)
	code, _, errs := run(t, false, "push", "local", "--yes", "--mirror", "-c", f.cfg)
	if got := names(t, build); code != 2 || got != "app.js index.html" || !strings.Contains(errs, "se sobrepõem") {
		t.Fatalf("código %d, origem [%s]\n%s", code, got, errs)
	}
}
