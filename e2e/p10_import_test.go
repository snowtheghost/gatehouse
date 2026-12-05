package e2e

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
)

const p10Header = "email,name,ticket_type\n"

// Spec: "Each valid row issues one complimentary ticket (price 0, no order, no ledger entry)
// with that holder." "Invalid rows are skipped and reported as errors: [{row, reason}], where
// row counts data rows from 1. Valid rows are still imported."
func TestP10ImportValidAndInvalidRows(t *testing.T) {
	base := p10Base(t)
	w := p10NewWorld(t, base, 5)
	res := p10Import(t, w, p10Header+
		"a@example.com,Ann,General\n"+ // 1
		"not-an-email,Bad,General\n"+ // 2 invalid email
		"b@example.com,Bob,Nope\n"+ // 3 unknown ticket type
		"c@example.com,Cy,General\n"+ // 4
		"d@example.com,,General\n"+ // 5 no name
		"e@example.com,Eve\n"+ // 6 missing a column
		",Fay,General\n"+ // 7 no email
		"\"g@example.com\",\"Gil \"\"G\"\", Jr.\",\"General\"\n"+ // 8 quoted
		"h@example.com,Hal,\n"+ // 9 no ticket type
		"i@example.com,Ivy,General,extra\n") // 10 more cells than the header
	if res.Imported != 3 {
		t.Fatalf("imported %d, want 3: %+v", res.Imported, res)
	}
	var rows []int
	for _, e := range res.Errors {
		if strings.TrimSpace(e.Reason) == "" {
			t.Fatalf("row %d has no reason", e.Row)
		}
		rows = append(rows, e.Row)
	}
	if fmt.Sprint(rows) != "[2 3 5 6 7 9 10]" {
		t.Fatalf("error rows %v, want [2 3 5 6 7 9 10] in row order", rows)
	}
	got := p10SQL(t, fmt.Sprintf(`SELECT string_agg(holder_email || '|' || holder_name, ';' ORDER BY seq) FROM tickets
		WHERE event_id = '%s' AND org_id = '%s' AND ticket_type_id = '%s' AND order_id IS NULL AND price_cents = 0
		  AND status = 'valid' AND checked_in_at IS NULL;`, w.eventID, w.orgID, w.ttID))
	if got != `a@example.com|Ann;c@example.com|Cy;g@example.com|Gil "G", Jr.` {
		t.Fatalf("tickets %q", got)
	}
	codes := p10SQL(t, fmt.Sprintf(`SELECT count(DISTINCT code) || ' ' || min(length(code)) FROM tickets WHERE event_id = '%s';`, w.eventID))
	if codes != "3 26" {
		t.Fatalf("codes: %q, want 3 distinct 26-character codes", codes)
	}
	if c := p10Counts(t, w); c != "3 3 0" {
		t.Fatalf("tickets sold held = %q, want 3 3 0 (remaining 2)", c)
	}
	none := p10SQL(t, fmt.Sprintf(`SELECT (SELECT count(*) FROM ledger WHERE org_id = '%[1]s') + (SELECT count(*) FROM orders WHERE org_id = '%[1]s');`, w.orgID))
	if none != "0" {
		t.Fatalf("an import wrote %s ledger entries or orders", none)
	}
}

// Spec: "If the valid rows need more tickets than remaining for any ticket type, the whole
// import is rejected with 409 sold_out and nothing is created."
func TestP10ImportOverRemainingCreatesNothing(t *testing.T) {
	base := p10Base(t)

	t.Run("one ticket type", func(t *testing.T) {
		w := p10NewWorld(t, base, 2)
		r := p10Upload(t, w.importURL(), w.tok, []byte(p10Header+
			"p1@example.com,P,General\nbad,P,General\np2@example.com,P,General\np3@example.com,P,General\n"))
		p10ExpectErr(t, r, 409, "sold_out")
		if c := p10Counts(t, w); c != "0 0 0" {
			t.Fatalf("tickets sold held = %q after a refused import", c)
		}
	})

	t.Run("any ticket type short refuses all", func(t *testing.T) {
		w := p10NewWorld(t, base, 5)
		vip := p10AddTicketType(t, w, "VIP", 1)
		r := p10Upload(t, w.importURL(), w.tok, []byte(p10Header+
			"p1@example.com,P,General\np2@example.com,P,VIP\np3@example.com,P,General\np4@example.com,P,VIP\n"))
		p10ExpectErr(t, r, 409, "sold_out")
		if c := p10Counts(t, w); c != "0 0 0" {
			t.Fatalf("General: tickets sold held = %q after a refused import", c)
		}
		if s := p10SQL(t, "SELECT sold FROM ticket_types WHERE id = '"+vip+"';"); s != "0" {
			t.Fatalf("VIP sold %s", s)
		}
	})

	t.Run("held units count against remaining", func(t *testing.T) {
		w := p10NewWorld(t, base, 3)
		p10SQL(t, "UPDATE ticket_types SET held = 2 WHERE id = '"+w.ttID+"';")
		p10ExpectErr(t, p10Upload(t, w.importURL(), w.tok, []byte(p10Header+"p1@example.com,P,General\np2@example.com,P,General\n")), 409, "sold_out")
		if res := p10Import(t, w, p10Header+"p1@example.com,P,General\n"); res.Imported != 1 {
			t.Fatalf("imported %d", res.Imported)
		}
		if c := p10Counts(t, w); c != "1 1 2" {
			t.Fatalf("tickets sold held = %q, want 1 1 2", c)
		}
		p10ExpectErr(t, p10Upload(t, w.importURL(), w.tok, []byte(p10Header+"p3@example.com,P,General\n")), 409, "sold_out")
	})

	t.Run("exactly remaining fits", func(t *testing.T) {
		w := p10NewWorld(t, base, 2)
		if res := p10Import(t, w, p10Header+"p1@example.com,P,General\np2@example.com,P,General\n"); res.Imported != 2 {
			t.Fatalf("imported %d", res.Imported)
		}
		if c := p10Counts(t, w); c != "2 2 0" {
			t.Fatalf("tickets sold held = %q", c)
		}
	})
}

// Spec: "A file over 1 MB (1,048,576 bytes) or with more than 1,000 data rows returns 413
// payload_too_large."
func TestP10ImportLimits(t *testing.T) {
	base := p10Base(t)
	rows := func(n int) string {
		var b strings.Builder
		b.WriteString(p10Header)
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "p%d@example.com,P,General\n", i)
		}
		return b.String()
	}
	// sized returns a valid file of exactly n bytes: one row whose ignored extra column pads it.
	sized := func(n int) []byte {
		head := "email,name,ticket_type,note\nx@example.com,X,General,"
		return []byte(head + strings.Repeat("x", n-len(head)-1) + "\n")
	}

	t.Run("1001 rows", func(t *testing.T) {
		w := p10NewWorld(t, base, 5000)
		p10ExpectErr(t, p10Upload(t, w.importURL(), w.tok, []byte(rows(1001))), 413, "payload_too_large")
		if c := p10Counts(t, w); c != "0 0 0" {
			t.Fatalf("tickets sold held = %q", c)
		}
	})
	t.Run("1000 rows", func(t *testing.T) {
		w := p10NewWorld(t, base, 5000)
		if res := p10Import(t, w, rows(1000)); res.Imported != 1000 || len(res.Errors) != 0 {
			t.Fatalf("imported %d errors %v", res.Imported, res.Errors)
		}
		if c := p10Counts(t, w); c != "1000 1000 0" {
			t.Fatalf("tickets sold held = %q", c)
		}
	})
	t.Run("exactly 1 MB", func(t *testing.T) {
		w := p10NewWorld(t, base, 5)
		if res := p10Import(t, w, string(sized(1<<20))); res.Imported != 1 {
			t.Fatalf("imported %d errors %v", res.Imported, res.Errors)
		}
	})
	t.Run("1 MB plus one byte", func(t *testing.T) {
		w := p10NewWorld(t, base, 5)
		p10ExpectErr(t, p10Upload(t, w.importURL(), w.tok, sized(1<<20+1)), 413, "payload_too_large")
		if c := p10Counts(t, w); c != "0 0 0" {
			t.Fatalf("tickets sold held = %q", c)
		}
	})
	t.Run("1.1 MB", func(t *testing.T) {
		w := p10NewWorld(t, base, 5)
		big := p10Header + "a@example.com," + strings.Repeat("x", 1_100_000) + ",General\n"
		p10ExpectErr(t, p10Upload(t, w.importURL(), w.tok, []byte(big)), 413, "payload_too_large")
	})
}

// Malformed multipart, a missing file and a file that isn't the spec's CSV are 400.
func TestP10ImportBadFiles(t *testing.T) {
	base := p10Base(t)
	w := p10NewWorld(t, base, 50)

	t.Run("not multipart", func(t *testing.T) {
		p10ExpectErr(t, p10Do(t, "POST", w.importURL(), w.tok, "application/json", []byte(`{"file":"x"}`)), 400, "validation_error")
		p10ExpectErr(t, p10Do(t, "POST", w.importURL(), w.tok, "", nil), 400, "validation_error")
		p10ExpectErr(t, p10Do(t, "POST", w.importURL(), w.tok, "text/csv", []byte(p10Header)), 400, "validation_error")
	})
	t.Run("multipart without boundary", func(t *testing.T) {
		p10ExpectErr(t, p10Do(t, "POST", w.importURL(), w.tok, "multipart/form-data", []byte(p10Header)), 400, "validation_error")
	})
	t.Run("malformed multipart", func(t *testing.T) {
		p10ExpectErr(t, p10Do(t, "POST", w.importURL(), w.tok, "multipart/form-data; boundary=zzz", []byte("garbage\r\n")), 400, "validation_error")
		trunc := []byte("--zzz\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.csv\"\r\n\r\nemail,name,ticket_type\n")
		p10ExpectErr(t, p10Do(t, "POST", w.importURL(), w.tok, "multipart/form-data; boundary=zzz", trunc), 400, "validation_error")
	})
	t.Run("no file field", func(t *testing.T) {
		body, ct := p10Multipart(t, "other", []byte(p10Header))
		p10ExpectErr(t, p10Do(t, "POST", w.importURL(), w.tok, ct, body), 400, "validation_error")
		empty := []byte("--zzz--\r\n")
		p10ExpectErr(t, p10Do(t, "POST", w.importURL(), w.tok, "multipart/form-data; boundary=zzz", empty), 400, "validation_error")
	})
	for name, content := range map[string]string{
		"empty file":        "",
		"wrong header":      "wrong,header\n1,2\n",
		"missing column":    "email,name\na@example.com,A\n",
		"duplicate column":  "email,name,ticket_type,email\n",
		"no header":         "a@example.com,Ann,General\n",
		"bare quote":        p10Header + "a@example.com,An\"n,General\n",
		"unclosed quote":    p10Header + "a@example.com,\"Ann,General\n",
		"invalid UTF-8":     p10Header + "a@example.com,\xff\xfe,General\n",
		"UTF-16 BOM header": "\xff\xfee\x00m\x00a\x00i\x00l\x00\n\x00",
	} {
		t.Run(name, func(t *testing.T) {
			p10ExpectErr(t, p10Upload(t, w.importURL(), w.tok, []byte(content)), 400, "validation_error")
		})
	}
	if c := p10Counts(t, w); c != "0 0 0" {
		t.Fatalf("a refused file created tickets: %q", c)
	}

	t.Run("header only", func(t *testing.T) {
		r := p10Upload(t, w.importURL(), w.tok, []byte(p10Header))
		if r.Status != 200 || !strings.Contains(string(r.Body), `"imported":0`) || !strings.Contains(string(r.Body), `"errors":[]`) {
			t.Fatalf("header only: %d %s", r.Status, r.Body)
		}
	})
}

// Decisions: a UTF-8 BOM is ignored; header names match in any order and case, with
// surrounding spaces; extra columns are ignored; CRLF line ends work; the ticket type
// name matches exactly (after trimming the cell); a NUL or control character in a name
// is an invalid row.
func TestP10ImportHeaderVariants(t *testing.T) {
	base := p10Base(t)
	w := p10NewWorld(t, base, 50)
	res := p10Import(t, w, "\xef\xbb\xbfTicket_Type, Email ,company,NAME\r\n"+
		"General,a@example.com,Acme,Ann\r\n"+
		" General ,b@example.com,,  Bob  \r\n"+
		"general,c@example.com,,Cy\r\n"+
		"General,d@example.com,,D\x00n\r\n"+
		"General,e@example.com,,Ünïcødé 名前\r\n")
	if res.Imported != 3 || len(res.Errors) != 2 || res.Errors[0].Row != 3 || res.Errors[1].Row != 4 {
		t.Fatalf("got %+v, want 3 imported and rows 3 (wrong case) and 4 (NUL) refused", res)
	}
	got := p10SQL(t, fmt.Sprintf(`SELECT string_agg(holder_email || '|' || holder_name, ';' ORDER BY seq) FROM tickets WHERE event_id = '%s';`, w.eventID))
	if got != "a@example.com|Ann;b@example.com|Bob;e@example.com|Ünïcødé 名前" {
		t.Fatalf("tickets %q", got)
	}
}

// Spec: "Check in tickets, view attendees, import and export CSV, upload covers: Owner Yes,
// Staff Yes, Attendee No." Errors come in the order 401, 404, 403, 400, 409; a non-member
// gets 404.
func TestP10ImportAccess(t *testing.T) {
	base := p10Base(t)
	w := p10NewWorld(t, base, 50)
	ok := []byte(p10Header + "a@example.com,Ann,General\n")
	junk := []byte("not,the,header\n")

	p10ExpectErr(t, p10Upload(t, w.importURL(), "", ok), 401, "unauthenticated")
	p10ExpectErr(t, p10Upload(t, w.importURL(), "not-a-token", junk), 401, "unauthenticated")
	noOrg := base + "/api/orgs/org_nope/events/" + w.eventID + "/attendees/import"
	p10ExpectErr(t, p10Upload(t, noOrg, "", ok), 401, "unauthenticated")

	_, stranger := p10Register(t, base, "Stranger")
	p10ExpectErr(t, p10Upload(t, w.importURL(), stranger, ok), 404, "not_found")
	p10ExpectErr(t, p10Upload(t, w.importURL(), stranger, junk), 404, "not_found")
	p10ExpectErr(t, p10Do(t, "POST", w.importURL(), stranger, "application/json", []byte("{")), 404, "not_found")

	// The owner of another org can't reach this event through their own org.
	other := p10NewWorld(t, base, 5)
	cross := base + "/api/orgs/" + other.orgID + "/events/" + w.eventID + "/attendees/import"
	p10ExpectErr(t, p10Upload(t, cross, other.tok, ok), 404, "not_found")
	p10ExpectErr(t, p10Upload(t, cross, other.tok, junk), 404, "not_found")
	for _, ev := range []string{"evt_doesnotexist", "BAD%20ID", strings.Repeat("e", 80)} {
		p10ExpectErr(t, p10Upload(t, base+"/api/orgs/"+w.orgID+"/events/"+ev+"/attendees/import", w.tok, junk), 404, "not_found")
	}
	if c := p10Counts(t, w); c != "0 0 0" {
		t.Fatalf("refused requests created tickets: %q", c)
	}

	staff := p10Member(t, w, "staff")
	if r := p10Upload(t, w.importURL(), staff, ok); r.Status != 200 {
		t.Fatalf("staff import: %d %s", r.Status, r.Body)
	}
	if r := p10Upload(t, w.importURL(), w.tok, ok); r.Status != 200 {
		t.Fatalf("owner import: %d %s", r.Status, r.Body)
	}
	if c := p10Counts(t, w); c != "2 2 0" {
		t.Fatalf("tickets sold held = %q", c)
	}
}

// Decision: importing into a cancelled event is 409 event_cancelled (spec: adding to a
// cancelled event's ticket types is event_cancelled); a draft event accepts imports.
func TestP10ImportEventState(t *testing.T) {
	base := p10Base(t)
	w := p10NewWorld(t, base, 50)
	cancelled, _ := p10AddEvent(t, w, "cancelled")
	draft, draftTT := p10AddEvent(t, w, "draft")
	ok := []byte(p10Header + "a@example.com,Ann,General\n")
	url := func(ev string) string { return base + "/api/orgs/" + w.orgID + "/events/" + ev + "/attendees/import" }

	p10ExpectErr(t, p10Upload(t, url(cancelled), w.tok, ok), 409, "event_cancelled")
	p10ExpectErr(t, p10Upload(t, url(cancelled), w.tok, []byte(p10Header)), 409, "event_cancelled")
	p10ExpectErr(t, p10Upload(t, url(cancelled), w.tok, []byte("wrong\n")), 400, "validation_error") // 400 before 409
	if n := p10SQL(t, "SELECT count(*) FROM tickets WHERE event_id = '"+cancelled+"';"); n != "0" {
		t.Fatalf("cancelled event got %s tickets", n)
	}

	if r := p10Upload(t, url(draft), w.tok, ok); r.Status != 200 {
		t.Fatalf("draft import: %d %s", r.Status, r.Body)
	}
	if n := p10SQL(t, "SELECT sold FROM ticket_types WHERE id = '"+draftTT+"';"); n != "1" {
		t.Fatalf("draft ticket type sold %s", n)
	}
}

// Overselling is the most expensive bug: parallel imports into one ticket type never
// issue more than its quantity.
func TestP10ImportConcurrentNeverOversells(t *testing.T) {
	base := p10Base(t)
	w := p10NewWorld(t, base, 10)
	const n = 30
	var wg sync.WaitGroup
	statuses := make([]int, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := p10Upload(t, w.importURL(), w.tok, []byte(fmt.Sprintf(p10Header+"c%d@example.com,C,General\n", i)))
			statuses[i] = r.Status
			if r.Status == 409 && r.errCode(t) != "sold_out" {
				t.Errorf("409 code %s", r.Body)
			}
		}(i)
	}
	wg.Wait()
	count := map[int]int{}
	for _, s := range statuses {
		count[s]++
	}
	if count[http.StatusOK] != 10 || count[http.StatusConflict] != n-10 {
		t.Fatalf("statuses %v, want 10 x 200 and %d x 409", count, n-10)
	}
	if c := p10Counts(t, w); c != "10 10 0" {
		t.Fatalf("tickets sold held = %q, want 10 10 0", c)
	}
}

// Rows are numbered by data row, not by line: a quoted cell may span lines.
func TestP10ImportRowNumbersCountDataRows(t *testing.T) {
	base := p10Base(t)
	w := p10NewWorld(t, base, 50)
	res := p10Import(t, w, p10Header+
		"a@example.com,\"Multi\nLine\",General\n"+ // 1: newline in a name is a control character
		"\n"+ // blank lines are not data rows
		"b@example.com,Bob,General\n"+ // 2
		"bad,Bad,General\n") // 3
	var rows []int
	for _, e := range res.Errors {
		rows = append(rows, e.Row)
	}
	sort.Ints(rows)
	if res.Imported != 1 || fmt.Sprint(rows) != "[1 3]" {
		t.Fatalf("got %+v, want 1 imported and rows [1 3] refused", res)
	}
}
