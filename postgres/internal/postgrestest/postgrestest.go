package postgrestest

import (
	"strings"
	"testing"

	"github.com/standards-lab/sqlate"
	pgdialect "github.com/standards-lab/sqlate/postgres"
	"github.com/standards-lab/sqlate/sqltest"
)

// Key is the cache key of capability whose hash is the digit n repeated 64 times.
func Key(capability string, n int) string {
	return capability + "/" + strings.Repeat(string(rune('0'+n)), 64)
}

// Scripted opens a [sqlate.DB] in the PostgreSQL dialect over sqltest's scripted driver, which
// answers each statement with the next of responses, and returns it with the driver's recorder.
func Scripted(t *testing.T, responses ...sqltest.Response) (*sqlate.DB, *sqltest.Recorder) {
	t.Helper()
	pool, rec := sqltest.Open(t, responses...)
	return sqlate.Wrap(pool, pgdialect.Dialect{}), rec
}
