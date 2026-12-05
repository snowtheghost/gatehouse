package e2e

import (
	"encoding/csv"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// Spec: "Columns are ticket_id, email, name, ticket_type, status, checked_in_at, with every
// ticket of the event in every status." "The file must be safe to open in Excel or Google
// Sheets, whatever attendees typed as their name." (T5: = + - @ tab CR get a leading ').
func TestP10ExportColumnsStatusesAndFormulaSafety(t *testing.T) {
	base := p10Base(t)
	w := p10NewWorld(t, base, 50)
	p10AddTicketType(t, w, "@VIP", 10)
	p10Import(t, w, p10Header+
		"ann@example.com,\"=HYPERLINK(\"\"http://evil\"\",\"\"x\"\")\",General\n"+
		"=cmd@example.com,\"+cmd|' /C calc'!A0\",General\n"+
		"q@example.com,@SUM(1),@VIP\n"+
		"m@example.com,-2+3,General\n"+
		"gil@example.com,\"Gil \"\"G\"\", Jr.\",General\n"+
		"plain@example.com,Plain Name,General\n")
	// Names with a leading tab or CR can't come through the import (cells are trimmed), so
	// seed them; plus a checked-in, a void and a bought ticket, and a ticket of another event.
	other, otherTT := p10AddEvent(t, w, "published")
	p10SQL(t, `
INSERT INTO tickets (id, code, org_id, event_id, ticket_type_id, holder_email, holder_name, price_cents)
VALUES ('tkt_p10tab' || :'r', 'TABCODE' || :'r', :'org', :'ev', :'tt', 'tab@example.com', E'\tTab', 0),
       ('tkt_p10cr' || :'r', 'CRCODE' || :'r', :'org', :'ev', :'tt', 'cr@example.com', E'\rCR', 0),
       ('tkt_p10oth' || :'r', 'OTHERCODE' || :'r', :'org', :'other', :'othertt', 'other@example.com', 'Other Event', 0);
UPDATE tickets SET status = 'checked_in', checked_in_at = '2030-01-01T10:05:06.789Z' WHERE event_id = :'ev' AND holder_email = 'plain@example.com';
UPDATE tickets SET status = 'void', voided_at = now() WHERE event_id = :'ev' AND holder_email = 'm@example.com';`,
		"org", w.orgID, "ev", w.eventID, "tt", w.ttID, "r", p10Rand(), "other", other, "othertt", otherTT)

	r := p10Do(t, "GET", w.exportURL(), w.tok, "", nil)
	if r.Status != 200 {
		t.Fatalf("export: %d %s", r.Status, r.Body)
	}
	if ct := r.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type %q", ct)
	}
	if cd := r.Header.Get("Content-Disposition"); !regexp.MustCompile(`^attachment; filename="[a-z0-9_.-]+\.csv"$`).MatchString(cd) {
		t.Fatalf("Content-Disposition %q", cd)
	}
	recs, err := csv.NewReader(strings.NewReader(string(r.Body))).ReadAll()
	if err != nil {
		t.Fatalf("export is not CSV: %v\n%s", err, r.Body)
	}
	if fmt.Sprint(recs[0]) != "[ticket_id email name ticket_type seat status checked_in_at]" { // Addendum B: seat after ticket_type
		t.Fatalf("header %q", recs[0])
	}
	ids := p10SQL(t, `SELECT string_agg(id, ',' ORDER BY seq) FROM tickets WHERE event_id = :'ev';`, "ev", w.eventID)
	var gotIDs []string
	for _, rec := range recs[1:] {
		gotIDs = append(gotIDs, rec[0])
		for _, cell := range rec {
			if cell != "" && strings.ContainsRune("=+-@\t\r", rune(cell[0])) {
				t.Errorf("formula cell %q", cell)
			}
		}
	}
	if strings.Join(gotIDs, ",") != ids {
		t.Fatalf("ticket ids %v, want every ticket of the event oldest first: %s", gotIDs, ids)
	}
	byEmail := map[string][]string{}
	for _, rec := range recs[1:] {
		byEmail[strings.TrimPrefix(rec[1], "'")] = rec
	}
	want := map[string]string{
		"ann@example.com":   `'=HYPERLINK("http://evil","x")|General||valid|`,
		"=cmd@example.com":  `'+cmd|' /C calc'!A0|General||valid|`,
		"q@example.com":     `'@SUM(1)|'@VIP||valid|`,
		"m@example.com":     `'-2+3|General||void|`,
		"gil@example.com":   `Gil "G", Jr.|General||valid|`,
		"plain@example.com": `Plain Name|General||checked_in|2030-01-01T10:05:06.789Z`,
		"tab@example.com":   "'\tTab|General||valid|",
		"cr@example.com":    "'\rCR|General||valid|",
	}
	for email, row := range want {
		rec, ok := byEmail[email]
		if !ok {
			t.Errorf("no row for %s", email)
			continue
		}
		if got := strings.Join(rec[2:], "|"); got != row {
			t.Errorf("%s: got %q, want %q", email, got, row)
		}
	}
	if byEmail["=cmd@example.com"][1] != "'=cmd@example.com" {
		t.Errorf("email cell not defused: %q", byEmail["=cmd@example.com"][1])
	}
	if len(recs) != 1+len(want) {
		t.Fatalf("%d rows, want %d (only this event's tickets)", len(recs)-1, len(want))
	}
	codes := p10SQL(t, `SELECT string_agg(code, ' ') FROM tickets WHERE event_id = :'ev';`, "ev", w.eventID)
	for _, code := range strings.Fields(codes) {
		if strings.Contains(string(r.Body), code) {
			t.Fatalf("export leaks ticket code %s", code)
		}
	}
}

func TestP10ExportAccess(t *testing.T) {
	base := p10Base(t)
	w := p10NewWorld(t, base, 50)

	expectErr(t, p10Do(t, "GET", w.exportURL(), "", "", nil), 401, "unauthenticated")
	expectErr(t, p10Do(t, "GET", base+"/api/orgs/org_nope/events/"+w.eventID+"/attendees.csv", "", "", nil), 401, "unauthenticated")
	_, _, stranger := newUser(t, base)
	expectErr(t, p10Do(t, "GET", w.exportURL(), stranger, "", nil), 404, "not_found")
	other := p10NewWorld(t, base, 5)
	expectErr(t, p10Do(t, "GET", base+"/api/orgs/"+other.orgID+"/events/"+w.eventID+"/attendees.csv", other.tok, "", nil), 404, "not_found")
	expectErr(t, p10Do(t, "GET", base+"/api/orgs/"+w.orgID+"/events/evt_nope/attendees.csv", w.tok, "", nil), 404, "not_found")

	staff := p10Member(t, w, "staff")
	r := p10Do(t, "GET", w.exportURL(), staff, "", nil)
	if r.Status != 200 || string(r.Body) != "ticket_id,email,name,ticket_type,seat,status,checked_in_at\n" {
		t.Fatalf("staff export of an empty event: %d %q", r.Status, r.Body)
	}
}

// T5 after leading whitespace: a cell is judged by its first character after leading
// whitespace, so " =HYPERLINK(...)" in a ticket type name or a holder name is guarded too.
func TestP10ExportGuardsFormulaAfterLeadingWhitespace(t *testing.T) {
	base := p10Base(t)
	w := p10NewWorld(t, base, 10)
	names := []string{` =HYPERLINK("http://x","y")`, "\t+1+1", " @SUM(1)"}
	r := p10Rand()
	for i, n := range names {
		// The holder gets the ticket type's name: psql variables carry only plain values.
		tt := p10AddTicketType(t, w, n, 10)
		p10SQL(t, `
INSERT INTO tickets (id, code, org_id, event_id, ticket_type_id, holder_email, holder_name, price_cents)
SELECT 'tkt_p10ws' || :'i' || :'r', 'WSCODE' || :'i' || :'r', :'org', :'ev', id, 'ws' || :'i' || '@example.com', name, 0
FROM ticket_types WHERE id = :'tt';`,
			"i", fmt.Sprint(i), "r", r, "org", w.orgID, "ev", w.eventID, "tt", tt)
	}
	res := p10Do(t, "GET", w.exportURL(), w.tok, "", nil)
	if res.Status != 200 {
		t.Fatalf("export: %d %s", res.Status, res.Body)
	}
	recs, err := csv.NewReader(strings.NewReader(string(res.Body))).ReadAll()
	if err != nil {
		t.Fatalf("export is not CSV: %v\n%s", err, res.Body)
	}
	got := map[string][]string{}
	for _, rec := range recs[1:] {
		got[rec[1]] = rec
	}
	for i, n := range names {
		rec, ok := got[fmt.Sprintf("ws%d@example.com", i)]
		if !ok {
			t.Fatalf("no row for ws%d@example.com:\n%s", i, res.Body)
		}
		if rec[2] != "'"+n || rec[3] != "'"+n {
			t.Errorf("name %q, ticket_type %q: want both %q", rec[2], rec[3], "'"+n)
		}
	}
}
