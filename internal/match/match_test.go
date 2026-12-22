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

// C6: detalhes do gitignore. "#" no começo é comentário, espaços finais sem "\" caem,
// e "**" sozinho exclui tudo abaixo da raiz.
func TestGitignoreDetails(t *testing.T) {
	tests := []struct {
		pats  []string
		rel   string
		isDir bool
		want  bool
	}{
		{[]string{"#a.txt"}, "a.txt", false, false},
		{[]string{"#a.txt"}, "#a.txt", false, false},
		{[]string{`\#a.txt`}, "#a.txt", false, true},
		{[]string{`\!a.txt`}, "!a.txt", false, true},
		{[]string{"*.log  "}, "x.log", false, true},
		{[]string{`a\ `}, "a ", false, true},
		{[]string{`a\ `}, "a", false, false},
		{[]string{"**"}, "x", false, true},
		{[]string{"**"}, "d/e/f.txt", false, true},
		{[]string{"**"}, "d", true, true},
		{[]string{"/**"}, "d/e", false, true},
	}
	for _, tc := range tests {
		m, err := New(tc.pats)
		if err != nil {
			t.Fatalf("%q: %v", tc.pats, err)
		}
		if got := m.Excluded(tc.rel, tc.isDir); got != tc.want {
			t.Errorf("%q %q dir=%v: got %v, want %v", tc.pats, tc.rel, tc.isDir, got, tc.want)
		}
	}
	if _, err := New([]string{"   "}); err == nil {
		t.Error(`"   " deveria ser padrão vazio`)
	}
}

// Literal ancora um caminho na raiz e escapa os curingas: o arquivo de config passado com -c
// pode ter "[" ou "*" no nome.
func TestLiteral(t *testing.T) {
	for _, rel := range []string{"conf/prod [1].json", "a*b?.json", "{x}.json", "#c.json", "!d.json", "e .json"} {
		m, err := New([]string{Literal(rel)})
		if err != nil {
			t.Fatalf("%q: %v", rel, err)
		}
		if !m.Excluded(rel, false) {
			t.Errorf("%q não excluído pelo padrão %q", rel, Literal(rel))
		}
		if m.Excluded("sub/"+rel, false) || m.Excluded("conf/prod 1.json", false) || m.Excluded("aXbY.json", false) {
			t.Errorf("%q excluiu demais", Literal(rel))
		}
	}
}

func TestNewBare(t *testing.T) {
	m, err := NewBare([]string{"*.log"})
	if err != nil {
		t.Fatal(err)
	}
	if m.Excluded("deployer.json", false) || m.Excluded(".git", true) || !m.Excluded("a/x.log", false) {
		t.Fatal("NewBare só exclui o que foi pedido")
	}
	if _, err := NewBare([]string{"["}); err == nil || !strings.Contains(err.Error(), "#0") {
		t.Fatal(err)
	}
}
