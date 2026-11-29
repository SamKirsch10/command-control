package postgres

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

// Column conversions for Postgres (TIMESTAMPTZ and JSONB). executions.go is
// shared verbatim with the sqlite package and only uses these helpers.

func timeCol(t time.Time) time.Time                    { return t }
func nullTimeCol(t *time.Time) sql.NullTime            { return nullTime(t) }
func jsonCol[T any](v T, empty string) json.RawMessage { return rawJSON(v, empty) }
func intCol(n int) int32                               { return int32(n) }
func nullIntCol(n *int) sql.NullInt32                  { return nullInt(n) }
func fromNullIntCol(n sql.NullInt32) *int              { return fromNullInt(n) }

func rawCol(r json.RawMessage) json.RawMessage {
	if len(r) == 0 {
		return json.RawMessage("{}")
	}
	return r
}

// conv collects conversion errors from several columns of a row.
type conv struct{ err error }

func (c *conv) fail(col string, err error) {
	if err != nil && c.err == nil {
		c.err = fmt.Errorf("decode %s: %w", col, err)
	}
}

func (c *conv) time(t time.Time) time.Time            { return t.UTC() }
func (c *conv) nullTime(t sql.NullTime) *time.Time    { return fromNullTime(t) }
func (c *conv) raw(r json.RawMessage) json.RawMessage { return r }

func decodeCol[T any](c *conv, r json.RawMessage, col string) T {
	v, err := store.DecodeJSON[T](string(r))
	c.fail(col, err)
	return v
}
