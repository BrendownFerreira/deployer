package skill_test

import (
	"syscall"
	"testing"
)

func TestReferenceKeepsHidden(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "AGENTS.md", "a\n")
	name, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.SetFileAttributes(name, syscall.FILE_ATTRIBUTE_HIDDEN); err != nil {
		t.Fatal(err)
	}
	if err := reference(root, "AGENTS.md"); err != nil {
		t.Fatal(err)
	}
	attrs, err := syscall.GetFileAttributes(name)
	if err != nil || attrs&syscall.FILE_ATTRIBUTE_HIDDEN == 0 || get(t, p) != "a\n"+block("\n") {
		t.Fatalf("atributos %#x %v %q", attrs, err, get(t, p))
	}
}
