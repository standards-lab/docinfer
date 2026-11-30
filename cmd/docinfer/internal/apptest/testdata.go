package apptest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// Testdata returns the path, from the working directory, of a fixture under pkg's test/testdata,
// for a test to read another package's fixtures in place: pkg is a package's slash-separated
// directory in the cmd/docinfer module, such as "internal/report", and elem, joined, the
// fixture's path under the package's test/testdata. The module's root is the directory of the
// go.mod nearest the working directory. A fixture that isn't there fails the test.
func Testdata(t testing.TB, pkg string, elem ...string) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := moduleRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	parts := []string{root, filepath.FromSlash(pkg), "test", "testdata"}
	for _, e := range elem {
		parts = append(parts, filepath.FromSlash(e))
	}
	path, err := filepath.Rel(dir, filepath.Join(parts...))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("apptest: %v", err)
	}
	return path
}

func moduleRoot(dir string) (string, error) {
	for d := dir; ; {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return d, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("apptest: %w", err)
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", fmt.Errorf("apptest: no go.mod at or above %s", dir)
		}
		d = parent
	}
}
