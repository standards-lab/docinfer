// Package postgrestest holds the fixtures the postgres package's two test packages share: the
// hook tests beside its export_test.go and the rest under test/.
//
// The package exports:
//
//   - [Key], a well-formed cache key for a capability, its hash one repeated digit
//   - [Scripted], a [sqlate.DB] in the PostgreSQL dialect over sqltest's scripted driver, with
//     the recorder of what the code ran
//
// It builds untagged, so the unit tier proves it, and no released file imports it.
package postgrestest
