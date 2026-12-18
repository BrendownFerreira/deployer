package manifest

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestManifestRoundTrip(t *testing.T) {
	ts := time.Date(2026, 12, 18, 10, 15, 0, 0, time.UTC)
	m := &Manifest{Hash: "xxh3-128", Created: ts, Origin: "host", Entries: []Entry{
		{Path: "a.txt", Kind: "file", Size: 3, Hash: "ab", Mode: "0664", RSize: 3, RMTime: ts},
		{Path: "d", Kind: "dir", Mode: "0775"},
	}}
	f := filepath.Join(t.TempDir(), "m.json")
	if err := m.Save(f); err != nil {
		t.Fatal(err)
	}
	got, err := Load(f)
	if err != nil {
		t.Fatal(err)
	}
	if got.Format != 1 {
		t.Fatalf("format = %d", got.Format)
	}
	m.Format = 1
	if !reflect.DeepEqual(got, m) {
		t.Fatalf("got %+v want %+v", got, m)
	}
	if got.Index()["d"].Kind != "dir" {
		t.Fatal("index")
	}
}

func TestMode(t *testing.T) {
	if s := ModeString(0o664); s != "0664" {
		t.Fatal(s)
	}
	if s := ModeString(0o2775); s != "2775" {
		t.Fatal(s)
	}
	v, err := ParseMode("2775")
	if err != nil || v != 0o2775 {
		t.Fatal(v, err)
	}
	if _, err := ParseMode("zz"); err == nil {
		t.Fatal("want error")
	}
}

func TestLoadRejectsFormat(t *testing.T) {
	f := filepath.Join(t.TempDir(), "m.json")
	if err := os.WriteFile(f, []byte(`{"format":2,"entries":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(f); err == nil {
		t.Fatal("want error")
	}
}
