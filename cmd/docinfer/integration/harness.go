package integration

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/standards-lab/go-core/process/processtest"
)

const envPrefix = "DOCINFER_"

const command = "github.com/standards-lab/docinfer/cmd/docinfer"

// Main is the suite's TestMain: it unsets every DOCINFER_ variable the
// suite inherited, so each run reads only the configuration directory its
// test writes, then builds the command once, with the race
// detector so the program runs under it too, runs the tests, and removes
// the build.
func Main(m *testing.M) {
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, envPrefix) {
			_ = os.Unsetenv(name)
		}
	}
	processtest.Main(m, command)
}

// Run runs the built program once with args, the arguments without the
// program name, on empty standard input, and returns its output and exit
// code. A nonzero code is a result, not a failure.
func Run(t testing.TB, args ...string) processtest.Result {
	t.Helper()
	return processtest.Run(t, processtest.Cmd{Args: args})
}

const mediaDir = "../../../integration/testdata"

// Media returns the contents of the integration medium name, such as
// shapes.png, read in place from the base module's integration/testdata.
// When that directory is absent, as it is beside the command's module zip,
// Media skips t, naming the directory; when the directory is present and
// name can't be read from it, Media fails t, naming the file.
func Media(t testing.TB, name string) []byte {
	t.Helper()
	dir, err := filepath.Abs(mediaDir)
	if err != nil {
		t.Fatalf("media %s: %v", name, err)
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		t.Skipf("media %s: no media directory at %s, as beside the command's module zip", name, dir)
	} else if err != nil {
		t.Fatalf("media %s: %v", name, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("media %s: the media directory %s is present, and %s isn't read: %v", name, dir, name, err)
	}
	return b
}
