package match

import (
	"strings"
	"testing"
)

func TestExcluded(t *testing.T) {
	tests := []struct {
		pats  []string
		rel   string
		isDir bool
		want  bool
	}{
		{[]string{"node_modules/"}, "node_modules", true, true},
		{[]string{"node_modules/"}, "a/node_modules", true, true},
		{[]string{"node_modules/"}, "node_modules", false, false},
		{[]string{"storage/logs/*"}, "storage/logs", true, false},
		{[]string{"storage/logs/*"}, "storage/logs/laravel.log", false, true},
		{[]string{"*.log", "!keep.log"}, "keep.log", false, false},
		{[]string{"cache/", "!cache/x"}, "cache/x", false, true},
		{[]string{"/.env"}, "sub/.env", false, false},
		{[]string{".env"}, "sub/.env", false, true},
		{[]string{"a/**"}, "a", true, false},
		{[]string{"a/**"}, "a/x", false, true},
		{nil, "deployer.json", false, true},
		{nil, ".git/HEAD", false, true},
		{nil, "sub/deployer.json", false, false},
	}
	for _, tc := range tests {
		m, err := New(tc.pats)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.Excluded(tc.rel, tc.isDir); got != tc.want {
			t.Errorf("%v %q dir=%v: got %v, want %v", tc.pats, tc.rel, tc.isDir, got, tc.want)
		}
	}
}

func TestRule(t *testing.T) {
	m, _ := New([]string{"*.log"})
	if got := m.Rule("a.log", false); got != "*.log" {
		t.Errorf("got %q", got)
	}
	if got := m.Rule("a.txt", false); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestNewInvalid(t *testing.T) {
	_, err := New([]string{"a/[b"})
	if err == nil || !strings.Contains(err.Error(), `#0 "a/[b"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestNewEmpty(t *testing.T) {
	for _, p := range []string{"", "!", "/"} {
		if _, err := New([]string{p}); err == nil {
			t.Errorf("%q: want error", p)
		}
	}
}
