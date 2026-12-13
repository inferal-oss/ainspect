// Package sqlitero opens other programs' SQLite databases read-only, for
// a moment, so ainspect never holds locks their writers wait on.
package sqlitero

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"

	_ "modernc.org/sqlite"
)

// Open opens path read-only with a short busy timeout. It fails if the
// file doesn't exist rather than creating it.
func Open(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(500)&_pragma=query_only(1)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// Columns returns the columns of table, or an error if it doesn't exist.
func Columns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query("SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		cols[n] = true
	}
	if len(cols) == 0 {
		return nil, fmt.Errorf("table %s not found", table)
	}
	return cols, rows.Err()
}

// Pick returns "COALESCE(col, fallback)" if the column exists, else the
// fallback, so queries survive schema changes between versions.
func Pick(cols map[string]bool, col, fallback string) string {
	if cols[col] {
		return "COALESCE(" + col + ", " + fallback + ")"
	}
	return fallback
}
