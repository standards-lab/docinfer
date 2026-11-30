package postgres

import "github.com/standards-lab/sqlate"

// NewUnchecked returns a Cache over db without [New]'s check of its driver, so a test probes the
// statements Get and Put send over a scripted driver and injects its errors.
func NewUnchecked(db *sqlate.DB) *Cache { return &Cache{db: db} }
