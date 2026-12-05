package attendees

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

func code(err error) string {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return fmt.Sprint(err)
}

func errRows(errs []RowError) string {
	var b []string
	for _, e := range errs {
		if e.Reason == "" {
			b = append(b, fmt.Sprintf("%d:no-reason", e.Row))
		}
		b = append(b, fmt.Sprint(e.Row))
	}
	return strings.Join(b, ",")
}

func TestParseImportRows(t *testing.T) {
	rows, errs, err := ParseImport([]byte("email,name,ticket_type\n" +
		"a@example.com,Ann,General\n" + // 1
		"not-an-email,Bad,General\n" + // 2
		" b@example.com , Bob ,  VIP \n" + // 3 trimmed
		"c@example.com,,General\n" + // 4 no name
		"d@example.com,Dee\n" + // 5 too few cells
		",Eve,General\n" + // 6 no email
		"f@example.com,Fay,\n" + // 7 no ticket type
		"g@example.com,Gil,General,x\n" + // 8 too many cells
		"h@example.com,\"H\x00\",General\n" + // 9 NUL
		"i@example.com," + strings.Repeat("é", 201) + ",General\n" + // 10 name too long
		"j@example.com," + strings.Repeat("é", 200) + ",General\n")) // 11 200 characters is fine
	if err != nil {
		t.Fatal(err)
	}
	if got := errRows(errs); got != "2,4,5,6,7,8,9,10" {
		t.Fatalf("error rows %s", got)
	}
	if len(rows) != 3 || rows[0] != (ImportRow{1, "a@example.com", "Ann", "General"}) ||
		rows[1] != (ImportRow{3, "b@example.com", "Bob", "VIP"}) || rows[2].Row != 11 {
		t.Fatalf("rows %+v", rows)
	}
}

func TestParseImportHeader(t *testing.T) {
	rows, errs, err := ParseImport([]byte("\xef\xbb\xbf Ticket_Type ,EMAIL,notes,Name\r\nGeneral,a@example.com,hi,Ann\r\n"))
	if err != nil || len(errs) != 0 || len(rows) != 1 || rows[0] != (ImportRow{1, "a@example.com", "Ann", "General"}) {
		t.Fatalf("rows %+v errs %+v err %v", rows, errs, err)
	}
	for name, file := range map[string]string{
		"empty":            "",
		"only a BOM":       "\xef\xbb\xbf",
		"wrong header":     "wrong,header\n1,2\n",
		"missing column":   "email,name\n",
		"duplicate column": "email,name,ticket_type,Email\n",
		"data, no header":  "a@example.com,Ann,General\n",
		"bare quote":       "email,name,ticket_type\na@example.com,A\"n,General\n",
		"unclosed quote":   "email,name,ticket_type\na@example.com,\"Ann,General\n",
		"invalid UTF-8":    "email,name,ticket_type\na@example.com,\xff,General\n",
	} {
		if _, _, err := ParseImport([]byte(file)); code(err) != apperr.Validation {
			t.Errorf("%s: got %v, want validation_error", name, err)
		}
	}
	if _, errs, err := ParseImport([]byte("email,name,ticket_type\n")); err != nil || len(errs) != 0 {
		t.Fatalf("header only: %v %v", errs, err)
	}
}

func TestParseImportLimits(t *testing.T) {
	file := func(n int) []byte {
		var b strings.Builder
		b.WriteString("email,name,ticket_type\n")
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "p%d@example.com,P,General\n\n", i) // blank lines are not data rows
		}
		return []byte(b.String())
	}
	if rows, _, err := ParseImport(file(MaxRows)); err != nil || len(rows) != MaxRows {
		t.Fatalf("%d rows: %d %v", MaxRows, len(rows), err)
	}
	if _, _, err := ParseImport(file(MaxRows + 1)); code(err) != apperr.PayloadTooLarge {
		t.Fatalf("%d rows: %v", MaxRows+1, err)
	}
	big := []byte("email,name,ticket_type\na@example.com,A,General\n")
	big = append(big, make([]byte, MaxFileBytes-len(big))...)
	for i := len(big) - 10; i < len(big); i++ {
		big[i] = '\n'
	}
	if _, _, err := ParseImport(big[:MaxFileBytes]); code(err) == apperr.PayloadTooLarge {
		t.Fatalf("exactly %d bytes refused", MaxFileBytes)
	}
	if _, _, err := ParseImport(append(big, '\n')); code(err) != apperr.PayloadTooLarge {
		t.Fatalf("%d bytes: %v", MaxFileBytes+1, err)
	}
}

func TestParseImportRowNumbers(t *testing.T) {
	_, errs, err := ParseImport([]byte("email,name,ticket_type\n\"bad\nemail\",A,General\n\na@example.com,A,General\nbad,B,General\n"))
	if err != nil || errRows(errs) != "1,3" {
		t.Fatalf("errs %+v err %v", errs, err)
	}
}

func TestPlanImport(t *testing.T) {
	types := []TicketType{{ID: "tt_a", Name: "General", Remaining: 2}, {ID: "tt_b", Name: "VIP", Remaining: 1},
		{ID: "tt_c", Name: "Twin", Remaining: 5}, {ID: "tt_d", Name: "Twin", Remaining: 5}}
	rows := []ImportRow{{1, "a@x.io", "A", "General"}, {2, "b@x.io", "B", "VIP"}, {3, "c@x.io", "C", "general"},
		{4, "d@x.io", "D", "Twin"}, {5, "e@x.io", "E", "General"}}
	comps, need, errs, err := PlanImport(rows, types)
	if err != nil {
		t.Fatal(err)
	}
	if errRows(errs) != "3,4" || len(comps) != 3 || need["tt_a"] != 2 || need["tt_b"] != 1 || len(need) != 2 {
		t.Fatalf("comps %+v need %v errs %+v", comps, need, errs)
	}
	if comps[1] != (Comp{TicketTypeID: "tt_b", Email: "b@x.io", Name: "B"}) {
		t.Fatalf("comp %+v", comps[1])
	}
	rows = append(rows, ImportRow{6, "f@x.io", "F", "VIP"})
	if _, _, _, err := PlanImport(rows, types); code(err) != apperr.SoldOut {
		t.Fatalf("over remaining: %v", err)
	}
	if _, _, _, err := PlanImport(rows[:1], []TicketType{{ID: "tt_a", Name: "General", Remaining: 0}}); code(err) != apperr.SoldOut {
		t.Fatalf("remaining 0: %v", err)
	}
}

func TestDefuse(t *testing.T) {
	for in, want := range map[string]string{
		"=1+1": "'=1+1", "+1": "'+1", "-2+3": "'-2+3", "@SUM(1)": "'@SUM(1)", "\tx": "'\tx", "\rx": "'\rx",
		" =1": "' =1", "\t +x": "'\t +x", "  @SUM(1)": "'  @SUM(1)", "\u00a0-1": "'\u00a0-1", "\n=1": "'\n=1",
		"": "", "Ann": "Ann", " Ann": " Ann", "   ": "   ", "a=b": "a=b", "'=x": "'=x", "名前": "名前",
	} {
		if got := Defuse(in); got != want {
			t.Errorf("Defuse(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAttendeeRecord(t *testing.T) {
	at := time.Date(2030, 1, 1, 5, 6, 7, 891000000, time.FixedZone("x", -5*3600))
	seat := "-A1"
	a := Attendee{TicketID: "tkt_1", Email: "=a@x.io", Name: "-1", TicketType: "@VIP", Seat: &seat, Status: "checked_in", CheckedInAt: &at}
	if got := fmt.Sprint(a.Record()); got != "[tkt_1 '=a@x.io '-1 '@VIP '-A1 checked_in 2030-01-01T10:06:07.891Z]" {
		t.Fatalf("record %s", got)
	}
	a.CheckedInAt, a.Seat = nil, nil
	if got := a.Record(); got[6] != "" || got[4] != "" {
		t.Fatalf("checked_in_at %q and seat %q, want empty", got[6], got[4])
	}
}

// Addendum B: "The export gains a seat column after ticket_type."
func TestExportHeaderHasSeatAfterTicketType(t *testing.T) {
	if got := fmt.Sprint(ExportHeader); got != "[ticket_id email name ticket_type seat status checked_in_at]" {
		t.Fatalf("header %s", got)
	}
}

// Addendum B: "CSV import: rows for a seated ticket type are invalid and reported in errors."
func TestPlanImportRefusesSeatedRows(t *testing.T) {
	types := []TicketType{{ID: "tt_g", Name: "General", Remaining: 5}, {ID: "tt_s", Name: "Seated", Remaining: 5, Seated: true}}
	rows := []ImportRow{{1, "a@x.io", "A", "General"}, {2, "b@x.io", "B", "Seated"}}
	comps, need, errs, err := PlanImport(rows, types)
	if err != nil || len(comps) != 1 || comps[0].TicketTypeID != "tt_g" || need["tt_s"] != 0 || len(errs) != 1 || errs[0].Row != 2 {
		t.Fatalf("comps %v need %v errs %v err %v", comps, need, errs, err)
	}
}
