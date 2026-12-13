package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

// Column conversions for SQLite (TEXT timestamps and JSON). executions.go is
// shared verbatim with the postgres package and only uses these helpers.

func timeCol(t time.Time) string              { return ts(t) }
func nullTimeCol(t *time.Time) sql.NullString { return nullTS(t) }
func jsonCol[T any](v T, empty string) string { return store.EncodeJSON(v, empty) }
func rawCol(r json.RawMessage) string {
	if len(r) == 0 {
		return "{}"
	}
	return string(r)
}
func intCol(n int) int64                  { return int64(n) }
func nullIntCol(n *int) sql.NullInt64     { return nullInt(n) }
func fromNullIntCol(n sql.NullInt64) *int { return fromNullInt(n) }

// conv collects conversion errors from several columns of a row.
type conv struct{ err error }

func (c *conv) fail(col string, err error) {
	if err != nil && c.err == nil {
		c.err = fmt.Errorf("decode %s: %w", col, err)
	}
}

func (c *conv) time(s string) time.Time {
	t, err := time.Parse(timeLayout, s)
	c.fail("timestamp", err)
	return t
}

func (c *conv) nullTime(s sql.NullString) *time.Time {
	if !s.Valid {
		return nil
	}
	t := c.time(s.String)
	return &t
}

func (c *conv) raw(s string) json.RawMessage { return json.RawMessage(s) }

func decodeCol[T any](c *conv, s, col string) T {
	v, err := store.DecodeJSON[T](s)
	c.fail(col, err)
	return v
}
