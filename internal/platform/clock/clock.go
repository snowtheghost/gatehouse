// Package clock formats every timestamp the API returns: UTC, millisecond precision, Z suffix.
package clock

import (
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// Layout is the one timestamp format in responses, e.g. 2027-03-14T14:00:00.000Z.
const Layout = "2006-01-02T15:04:05.000Z"

// Format renders t in UTC with Layout.
func Format(t time.Time) string { return t.UTC().Format(Layout) }

// Now returns the current time in UTC, truncated to Postgres' microsecond precision.
func Now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

// Time is a time.Time that marshals to JSON with Layout and scans from / encodes to
// Postgres timestamptz directly. Use it for entity fields; use *Time for nullable ones
// (nil marshals as null).
type Time struct{ time.Time }

// T wraps a time.Time.
func T(t time.Time) Time { return Time{t} }

func (t Time) MarshalJSON() ([]byte, error) { return json.Marshal(Format(t.Time)) }

// ScanTimestamptz lets pgx scan timestamptz into Time.
func (t *Time) ScanTimestamptz(v pgtype.Timestamptz) error {
	t.Time = v.Time.UTC()
	return nil
}

// TimestamptzValue lets pgx use Time as a timestamptz parameter.
func (t Time) TimestamptzValue() (pgtype.Timestamptz, error) {
	return pgtype.Timestamptz{Time: t.Time, Valid: true}, nil
}
