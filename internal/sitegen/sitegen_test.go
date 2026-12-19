package sitegen

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestCommittedSite checks that examples/site/www is exactly what the
// generator writes.
func TestCommittedSite(t *testing.T) {
	files, err := Generate("../..")
	if err != nil {
		t.Fatal(err)
	}
	www := "../../examples/site/www"
	seen := map[string]bool{}
	err = filepath.WalkDir(www, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(www, p)
		rel = filepath.ToSlash(rel)
		seen[rel] = true
		want, ok := files[rel]
		if !ok {
			t.Errorf("%s is not generated (run \"make generate\")", rel)
			return nil
		}
		got, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s is stale (run \"make generate\")", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name := range files {
		if !seen[name] {
			t.Errorf("%s is missing (run \"make generate\")", name)
		}
	}
}

// TestGenerateIsDeterministic runs the generator twice.
func TestGenerateIsDeterministic(t *testing.T) {
	a, err := Generate("../..")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Generate("../..")
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != len(b) {
		t.Fatalf("%d files, then %d", len(a), len(b))
	}
	for name, data := range a {
		if !bytes.Equal(data, b[name]) {
			t.Errorf("%s differs between two runs", name)
		}
	}
}
