package integration_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/standards-lab/docinfer/cmd/docinfer/integration"
)

type stopRecorder struct {
	testing.TB
	skipped, failed string
}

func (r *stopRecorder) Helper() {}

func (r *stopRecorder) Skipf(format string, args ...any) {
	r.skipped = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func (r *stopRecorder) Fatalf(format string, args ...any) {
	r.failed = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func recorded(t *testing.T, f func(testing.TB)) *stopRecorder {
	t.Helper()
	rec := &stopRecorder{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f(rec)
	}()
	<-done
	return rec
}

func mediaLayout(t *testing.T, media ...string) string {
	t.Helper()
	root := t.TempDir()
	suite := filepath.Join(root, "cmd", "docinfer", "integration")
	if err := os.MkdirAll(suite, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "integration", "testdata")
	if media != nil {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range media {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Chdir(suite)
	return dir
}

func TestMedia(t *testing.T) {
	names := []string{"shapes.png", "phrase.wav"}
	mediaLayout(t, names...)
	for _, name := range names {
		var got []byte
		rec := recorded(t, func(tb testing.TB) { got = integration.Media(tb, name) })
		if rec.skipped != "" || rec.failed != "" {
			t.Fatalf("%s: skipped %q, failed %q", name, rec.skipped, rec.failed)
		}
		if string(got) != name {
			t.Errorf("Media(%s) = %q, want the file's contents, %q", name, got, name)
		}
	}
}

func TestMedia_MissingFile(t *testing.T) {
	dir := mediaLayout(t, "shapes.png")
	rec := recorded(t, func(tb testing.TB) { integration.Media(tb, "no-such-medium.png") })
	want := "the media directory " + dir + " is present, and no-such-medium.png isn't read"
	if rec.skipped != "" || !strings.Contains(rec.failed, want) {
		t.Errorf("skipped %q, failed %q, want it to fail naming %q", rec.skipped, rec.failed, want)
	}
}

func TestMedia_DirectoryAbsent(t *testing.T) {
	dir := mediaLayout(t)
	rec := recorded(t, func(tb testing.TB) { integration.Media(tb, "shapes.png") })
	if rec.failed != "" || !strings.Contains(rec.skipped, "no media directory at "+dir) {
		t.Errorf("skipped %q, failed %q, want it to skip naming %s", rec.skipped, rec.failed, dir)
	}
}

func TestMediaOf_DirectoryAbsent(t *testing.T) {
	for _, tc := range []struct {
		name string
		eps  map[role]endpoint
		skip bool
	}{
		{"neither", map[role]endpoint{embedding: {}, agent: {}}, false},
		{"vision", map[role]endpoint{embedding: {}, vision: {}}, true},
		{"route transcription", map[role]endpoint{embedding: {}, transcription: {}}, true},
		{"chat transcription", map[role]endpoint{embedding: {}, audio: {}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := mediaLayout(t)
			rec := recorded(t, func(tb testing.TB) { mediaOf(tb, capabilities(tc.eps)) })
			if rec.failed != "" || strings.Contains(rec.skipped, dir) != tc.skip || (rec.skipped != "") != tc.skip {
				t.Errorf("skipped %q, failed %q, want skipped naming %s = %t", rec.skipped, rec.failed, dir, tc.skip)
			}
		})
	}
}

func TestMediaOf_ReadsWhatTheRunSends(t *testing.T) {
	mediaLayout(t, "shapes.png", "phrase.wav")
	eps := map[role]endpoint{embedding: {}, vision: {}, audio: {}}

	got := mediaOf(t, capabilities(eps))

	want := map[string][]byte{"shapes.png": []byte("shapes.png"), "phrase.wav": []byte("phrase.wav")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("mediaOf = %q, want %q", got, want)
	}
}
