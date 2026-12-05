package e2e

// Test-only seeding for piece 9 (check-in, attendee list). Names carry a ck prefix so they
// never collide with other pieces' helpers in this package; HTTP goes through client_test.go.
//
// Orgs, events, ticket types and tickets are inserted straight into the app's database,
// because the routes that create them belong to other pieces. GATEHOUSE_PSQL is a shell
// command that runs psql against that database; the default works where the app runs under
// `docker compose` on this machine. Example for a remote Docker host:
//
//	GATEHOUSE_PSQL='ssh <docker-host> docker exec -i jr-p9-db-1 psql -U gatehouse -d gatehouse'

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

// ckSQLSlots bounds concurrent psql runs (each may be an ssh connection).
var ckSQLSlots = make(chan struct{}, 4)

// ckStmt is one SQL statement whose values are only ever $1, $2, ... parameters.
type ckStmt struct {
	sql  string
	args []string
}

// psqlArg quotes v as a psql meta-command argument for \bind. It is a bound parameter value
// sent apart from the SQL text, never part of it; the quoting only keeps psql's own parser
// from splitting it (single quotes doubled, backslash and line breaks escaped).
var psqlArg = strings.NewReplacer(`\`, `\\`, `'`, `''`, "\n", `\n`, "\r", `\r`)

// ckSQL runs the statements in one psql session (each through \bind, so every value is a
// query parameter) and returns psql's unaligned, tuples-only output.
func ckSQL(t *testing.T, stmts ...ckStmt) string {
	t.Helper()
	var script strings.Builder
	for _, s := range stmts {
		script.WriteString(s.sql + "\n\\bind")
		for _, a := range s.args {
			script.WriteString(" '" + psqlArg.Replace(a) + "'")
		}
		script.WriteString(" \\g\n")
	}
	psql := os.Getenv("GATEHOUSE_PSQL")
	if psql == "" {
		psql = "docker compose exec -T db psql -U gatehouse -d gatehouse"
	}
	ckSQLSlots <- struct{}{}
	defer func() { <-ckSQLSlots }()
	cmd := exec.Command("sh", "-c", psql+" -X -q -t -A -v ON_ERROR_STOP=1")
	cmd.Stdin = strings.NewReader(script.String())
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("seed SQL failed (set GATEHOUSE_PSQL?): %v: %s", err, errb.String())
	}
	return strings.TrimSpace(out.String())
}

func ckQuery(t *testing.T, sql string, args ...string) string {
	t.Helper()
	return ckSQL(t, ckStmt{sql, args})
}

// ckPage checks a list response's shape and returns its items and next_cursor.
func ckPage(t *testing.T, r resp) ([]map[string]any, *string) {
	t.Helper()
	if r.Status != 200 {
		t.Fatalf("list: status %d: %s", r.Status, r.Body)
	}
	var p struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	if err := json.Unmarshal(r.Body, &p); err != nil || p.Items == nil {
		t.Fatalf("not a page: %s", r.Body)
	}
	return p.Items, p.NextCursor
}

// ckWorld is an org with an owner and a staff member (registered through the API), one
// published event and one ticket type.
type ckWorld struct {
	base, org, event, tt string
	owner, staff         string // tokens
}

func ckNewWorld(t *testing.T, base string) ckWorld {
	t.Helper()
	ownerUser, owner := register(t, base, uniqEmail())
	staffUser, staff := register(t, base, uniqEmail())
	w := ckWorld{base: base, org: ids.New(ids.Org), owner: owner, staff: staff}
	stmts := []ckStmt{
		{`INSERT INTO orgs (id, name, slug) VALUES ($1, 'P9 org', replace($1, '_', '-'))`, []string{w.org}},
		{`INSERT INTO memberships (org_id, user_id, role) VALUES ($1, $2, 'owner'), ($1, $3, 'staff')`,
			[]string{w.org, ownerUser["id"].(string), staffUser["id"].(string)}},
	}
	var ev []ckStmt
	w.event, w.tt, ev = ckEventStmts(w.org)
	ckSQL(t, append(stmts, ev...)...)
	return w
}

// ckEventStmts returns the ids and the statements for a published event in org with one
// ticket type.
func ckEventStmts(org string) (event, tt string, stmts []ckStmt) {
	event, tt = ids.New(ids.Event), ids.New(ids.TicketTyp)
	return event, tt, []ckStmt{
		{`INSERT INTO events (id, org_id, title, timezone, starts_at, ends_at, starts_at_local, ends_at_local, status)
			VALUES ($1, $2, 'P9 event', 'UTC', now() + interval '30 days', now() + interval '31 days',
			'2027-01-01T10:00', '2027-01-02T10:00', 'published')`, []string{event, org}},
		{`INSERT INTO ticket_types (id, event_id, name, price_cents, quantity) VALUES ($1, $2, 'General', 0, 1000000)`,
			[]string{tt, event}},
	}
}

// ckAddEvent adds another published event with a ticket type to org.
func ckAddEvent(t *testing.T, org string) (event, tt string) {
	t.Helper()
	event, tt, stmts := ckEventStmts(org)
	ckSQL(t, stmts...)
	return event, tt
}

type ckTicket struct {
	ID, Code, Email, Name, Status string
}

// ckTickets inserts complimentary tickets (no order) for event, oldest first. Empty fields
// get defaults: a fresh id, code and email, status valid. No tickets given: one default.
func ckTickets(t *testing.T, org, event, tt string, ts ...ckTicket) []ckTicket {
	t.Helper()
	if len(ts) == 0 {
		ts = []ckTicket{{}}
	}
	var stmts []ckStmt
	for i := range ts {
		tk := &ts[i]
		if tk.ID == "" {
			tk.ID = ids.New(ids.Ticket)
		}
		if tk.Code == "" {
			tk.Code = ids.TicketCode()
		}
		if tk.Status == "" {
			tk.Status = "valid"
		}
		if tk.Email == "" {
			tk.Email = uniqEmail()
		}
		stmts = append(stmts, ckStmt{`INSERT INTO tickets (id, code, org_id, event_id, ticket_type_id, holder_email,
				holder_name, status, price_cents, checked_in_at, voided_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8::text, 0,
				CASE WHEN $8::text = 'checked_in' THEN now() END, CASE WHEN $8::text = 'void' THEN now() END)`,
			[]string{tk.ID, tk.Code, org, event, tt, tk.Email, tk.Name, tk.Status}})
	}
	ckSQL(t, stmts...)
	return ts
}

func ckStatus(t *testing.T, ticketID string) string {
	t.Helper()
	return ckQuery(t, `SELECT status FROM tickets WHERE id = $1`, ticketID)
}

func (w ckWorld) url(event, tail string) string {
	return w.base + "/api/orgs/" + w.org + "/events/" + event + tail
}

func (w ckWorld) checkIn(t *testing.T, token, event, code string) resp {
	t.Helper()
	return do(t, "POST", w.url(event, "/check-in"), token, map[string]string{"code": code})
}
