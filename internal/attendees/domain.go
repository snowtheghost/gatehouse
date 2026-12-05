// Package attendees is CSV import and export of an event's tickets (piece 10). The
// attendee list route lives in checkin (piece 9).
package attendees

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/snowtheghost/gatehouse/internal/identity"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
)

// Spec: "A file over 1 MB (1,048,576 bytes) or with more than 1,000 data rows returns 413".
const (
	MaxFileBytes = 1 << 20
	MaxRows      = 1000
	maxNameChars = identity.MaxNameChars
)

// ImportRow is a data row whose cells are well-formed. Row counts data rows from 1.
type ImportRow struct {
	Row        int
	Email      string
	Name       string
	TicketType string
}

// RowError is an invalid row: skipped and reported back.
type RowError struct {
	Row    int    `json:"row"`
	Reason string `json:"reason"`
}

func tooLarge(format string, args ...any) error {
	return apperr.New(apperr.PayloadTooLarge, format, args...)
}

// ParseImport reads an import file. The header row names the columns email, name and
// ticket_type, in any order and case; extra columns are ignored; a UTF-8 BOM is skipped.
// A file that isn't UTF-8 CSV with that header is 400; over MaxFileBytes or MaxRows data
// rows is 413. A row with a missing or invalid cell is a RowError and the rest still import.
func ParseImport(data []byte) ([]ImportRow, []RowError, error) {
	if len(data) > MaxFileBytes {
		return nil, nil, tooLarge("the file is over %d bytes", MaxFileBytes)
	}
	if !utf8.Valid(data) {
		return nil, nil, apperr.Invalid("the file must be UTF-8")
	}
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	r.FieldsPerRecord = -1 // a row with the wrong number of cells is a RowError, not a broken file
	header, err := r.Read()
	if errors.Is(err, io.EOF) {
		return nil, nil, apperr.Invalid("the file is empty: it needs the header row email,name,ticket_type")
	}
	if err != nil {
		return nil, nil, csvErr(err)
	}
	col, err := columns(header)
	if err != nil {
		return nil, nil, err
	}
	var rows []ImportRow
	var errs []RowError
	for n := 1; ; n++ {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			return rows, errs, nil
		}
		if err != nil {
			return nil, nil, csvErr(err)
		}
		if n > MaxRows {
			return nil, nil, tooLarge("the file has more than %d data rows", MaxRows)
		}
		if len(rec) != len(header) {
			errs = append(errs, RowError{n, "the row must have one cell per header column"})
			continue
		}
		row := ImportRow{n, strings.TrimSpace(rec[col["email"]]), strings.TrimSpace(rec[col["name"]]),
			strings.TrimSpace(rec[col["ticket_type"]])}
		if reason := invalid(row); reason != "" {
			errs = append(errs, RowError{n, reason})
			continue
		}
		rows = append(rows, row)
	}
}

func csvErr(err error) error {
	var pe *csv.ParseError
	if errors.As(err, &pe) {
		return apperr.Invalid("the file is not valid CSV (line %d: %v)", pe.Line, pe.Err)
	}
	return apperr.Invalid("the file is not valid CSV")
}

// columns maps each required column to its index in the header.
func columns(header []string) (map[string]int, error) {
	col := map[string]int{}
	for i, h := range header {
		h = strings.ToLower(strings.TrimSpace(h))
		if h != "email" && h != "name" && h != "ticket_type" {
			continue
		}
		if _, dup := col[h]; dup {
			return nil, apperr.Invalid("the header names the column %s twice", h)
		}
		col[h] = i
	}
	if len(col) != 3 {
		return nil, apperr.Invalid("the header row must name the columns email, name and ticket_type")
	}
	return col, nil
}

// invalid returns why a row can't be imported, or "" if its cells are well-formed.
func invalid(r ImportRow) string {
	switch {
	case r.Email == "":
		return "email is required"
	case !identity.ValidEmail(r.Email):
		return "email is not a valid email address"
	case r.Name == "":
		return "name is required"
	case utf8.RuneCountInString(r.Name) > maxNameChars:
		return fmt.Sprintf("name must be at most %d characters", maxNameChars)
	case strings.IndexFunc(r.Name, unicode.IsControl) >= 0:
		return "name must not contain control characters"
	case r.TicketType == "":
		return "ticket_type is required"
	}
	return ""
}

// TicketType is a ticket type of the event as the import sees it, with fresh counters.
type TicketType struct {
	ID        string
	Name      string
	Remaining int
	Seated    bool
}

// Comp is a complimentary ticket to issue: price 0, no order, status valid.
type Comp struct {
	ID, Code     string // set by the service
	TicketTypeID string
	Email, Name  string
}

// PlanImport matches each row to the ticket type of the event with exactly that name. A row
// naming no ticket type (or a name two ticket types share), or a seated one (Addendum B: "rows
// for a seated ticket type are invalid and reported in errors"), is a RowError. If the matched
// rows need more tickets than a ticket type has remaining, the whole import is 409 sold_out.
// It returns the tickets to issue and how many each ticket type needs.
func PlanImport(rows []ImportRow, types []TicketType) ([]Comp, map[string]int, []RowError, error) {
	byName := map[string][]TicketType{}
	for _, t := range types {
		name := strings.TrimSpace(t.Name)
		byName[name] = append(byName[name], t)
	}
	comps := []Comp{}
	need := map[string]int{}
	var errs []RowError
	for _, r := range rows {
		match := byName[r.TicketType]
		if len(match) != 1 {
			reason := "ticket_type is not the name of a ticket type of this event"
			if len(match) > 1 {
				reason = "ticket_type names more than one ticket type of this event"
			}
			errs = append(errs, RowError{r.Row, reason})
			continue
		}
		if match[0].Seated {
			errs = append(errs, RowError{r.Row, "ticket_type is a seated ticket type: its seats are sold by orders only"})
			continue
		}
		need[match[0].ID]++
		comps = append(comps, Comp{TicketTypeID: match[0].ID, Email: r.Email, Name: r.Name})
	}
	for _, t := range types {
		if need[t.ID] > t.Remaining {
			return nil, nil, nil, apperr.New(apperr.SoldOut, "ticket type %q has %d tickets left; the import needs %d",
				t.Name, t.Remaining, need[t.ID])
		}
	}
	return comps, need, errs, nil
}

// SortErrors orders row errors by row.
func SortErrors(errs []RowError) []RowError {
	slices.SortStableFunc(errs, func(a, b RowError) int { return a.Row - b.Row })
	return errs
}

// ExportHeader is the export's header row (spec order).
// Addendum B: "The export gains a seat column after ticket_type."
var ExportHeader = []string{"ticket_id", "email", "name", "ticket_type", "seat", "status", "checked_in_at"}

// Attendee is one ticket of the event, as exported. Seat is nil for unseated ticket types.
type Attendee struct {
	TicketID    string
	Email       string
	Name        string
	TicketType  string
	Seat        *string
	Status      string
	CheckedInAt *time.Time
}

// Record is the attendee's export row with every cell defused.
func (a Attendee) Record() []string {
	at := ""
	if a.CheckedInAt != nil {
		at = clock.Format(*a.CheckedInAt)
	}
	seat := ""
	if a.Seat != nil {
		seat = *a.Seat
	}
	rec := []string{a.TicketID, a.Email, a.Name, a.TicketType, seat, a.Status, at}
	for i := range rec {
		rec[i] = Defuse(rec[i])
	}
	return rec
}

// Defuse makes a cell safe to open in Excel or Google Sheets (T5): a cell starting with
// tab or carriage return, or whose first character after leading whitespace (unicode.IsSpace,
// which a spreadsheet may skip) is = + - or @, gets a leading single quote, so it is shown
// as text and never run as a formula.
func Defuse(s string) string {
	first := strings.TrimLeftFunc(s, unicode.IsSpace)
	if s != "" && (strings.IndexByte("\t\r", s[0]) >= 0 || (first != "" && strings.IndexByte("=+-@", first[0]) >= 0)) {
		return "'" + s
	}
	return s
}
