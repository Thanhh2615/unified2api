package engine

// SQLite-only persistence.
//
// Upstream gemini-web2api-go supports MySQL/PostgreSQL through the SQL_DSN
// environment variable. unified2api keeps every embedded provider on a single
// pure-Go SQLite file so the binary stays static and the data lives next to the
// other providers' stores, so the dialect layer is reduced to SQLite and the
// driver imports for go-sql-driver/mysql and lib/pq are removed. The helper
// signatures are kept verbatim so the rest of the ported business code (about
// 70 queries written with "?" placeholders) needs no changes.

import (
	"database/sql"
	"fmt"
	"strings"
)

type dbDialect int

const (
	dialectSQLite dbDialect = iota
)

// curDialect is fixed at SQLite for the embedded engine.
var curDialect = dialectSQLite

// ── placeholder shim: getDB() returns *dbx, business code keeps .Exec/.Query/.QueryRow/.Begin ──

type dbx struct{ raw *sql.DB }

func (d *dbx) Exec(q string, a ...any) (sql.Result, error) { return d.raw.Exec(rebind(q), a...) }
func (d *dbx) Query(q string, a ...any) (*sql.Rows, error) { return d.raw.Query(rebind(q), a...) }
func (d *dbx) QueryRow(q string, a ...any) *sql.Row        { return d.raw.QueryRow(rebind(q), a...) }
func (d *dbx) Begin() (*txx, error) {
	t, err := d.raw.Begin()
	if err != nil {
		return nil, err
	}
	return &txx{t}, nil
}

type txx struct{ raw *sql.Tx }

func (t *txx) Exec(q string, a ...any) (sql.Result, error) { return t.raw.Exec(rebind(q), a...) }
func (t *txx) Query(q string, a ...any) (*sql.Rows, error) { return t.raw.Query(rebind(q), a...) }
func (t *txx) QueryRow(q string, a ...any) *sql.Row        { return t.raw.QueryRow(rebind(q), a...) }
func (t *txx) Commit() error                               { return t.raw.Commit() }
func (t *txx) Rollback() error                             { return t.raw.Rollback() }

// rebind is a no-op: SQLite uses "?" placeholders exactly like the ported queries do.
func rebind(q string) string { return q }

// insertID executes an INSERT and returns the auto-increment primary key.
// The query must not end with a semicolon; the key column is always named id.
func insertID(query string, args ...any) (int64, error) {
	res, err := getDB().Exec(query, args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// upsert builds a SQLite "insert or overwrite by primary key" statement.
// cols lists every column (primary key included), pk is the primary key.
func upsert(table string, cols, pk []string) string {
	ph := "?" + strings.Repeat(",?", len(cols)-1)
	return fmt.Sprintf("INSERT OR REPLACE INTO %s(%s) VALUES(%s)", table, strings.Join(cols, ", "), ph)
}

// schemaStatements splits the schema into single statements. modernc.org/sqlite
// tolerates multi-statement Exec, but splitting keeps one failing statement from
// hiding the rest and makes the error report pinpoint the offending DDL.
func schemaStatements(d dbDialect) []string {
	s := schema
	// Strip -- inline comments line by line before splitting on ";" because a
	// comment may contain a semicolon (for example a cookie string "k=v; k=v");
	// splitting first would cut a statement in the middle of a comment.
	var clean strings.Builder
	for _, ln := range strings.Split(s, "\n") {
		if i := strings.Index(ln, "--"); i >= 0 {
			ln = ln[:i]
		}
		clean.WriteString(ln)
		clean.WriteByte('\n')
	}
	var out []string
	for _, part := range strings.Split(clean.String(), ";") {
		if stmt := strings.TrimSpace(part); stmt != "" {
			out = append(out, stmt)
		}
	}
	return out
}
