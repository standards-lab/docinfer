package postgres_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/postgres"
	"github.com/standards-lab/docinfer/postgres/internal/postgrestest"
)

func TestStatementsList(t *testing.T) {
	var names []string
	for _, st := range postgres.Statements() {
		names = append(names, st.Name())
	}
	if want := []string{"hold_value", "lookup_values"}; !slices.Equal(names, want) {
		t.Fatalf("statements %v, want %v", names, want)
	}
}

func TestNewRefusesAnotherDriver(t *testing.T) {
	db, _ := postgrestest.Scripted(t)
	_, err := postgres.New(t.Context(), db)
	if !errors.Is(err, docinfer.ErrRequest) || !strings.Contains(err.Error(), "*sqltest.conn") {
		t.Fatalf("New over sqltest's driver: %v, want ErrRequest naming *sqltest.conn", err)
	}
}

func TestNewPanicsOnANilDB(t *testing.T) {
	defer func() {
		if p := recover(); p != "postgres: New: db is nil" {
			t.Errorf("New with a nil db: panic %v", p)
		}
	}()
	_, _ = postgres.New(t.Context(), nil)
}
