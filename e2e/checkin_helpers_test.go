package e2e

// Test-only seeding for piece 9 (check-in, attendee list). Names carry a ck prefix so they
// never collide with other pieces' helpers in this package; HTTP goes through client_test.go.
//
// Users, orgs, members, events and ticket types go through the API. Tickets are inserted
// straight into the app's database until the order routes are on main. GATEHOUSE_PSQL is a
// shell command that runs psql against that database; the default works where the app runs
// under `docker compose` on this machine. Example for a remote Docker host:
//
//	GATEHOUSE_PSQL='ssh <docker-host> docker exec -i jr-p9-db-1 psql -U gatehouse -d gatehouse'

import (
	"bytes"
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

// ckPsqlArg quotes v as a psql meta-command argument for \bind. It is a bound parameter value
// sent apart from the SQL text, never part of it; the quoting only keeps psql's own parser
// from splitting it (single quotes doubled, backslash and line breaks escaped).
var ckPsqlArg = strings.NewReplacer(`\`, `\\`, `'`, `''`, "\n", `\n`, "\r", `\r`)

// ckSQL runs the statements in one psql session (each through \bind, so every value is a
// query parameter) and returns psql's unaligned, tuples-only output.
func ckSQL(t *testing.T, stmts ...ckStmt) string {
	t.Helper()
	var script strings.Builder
	for _, s := range stmts {
		script.WriteString(s.sql + "\n\\bind")
		for _, a := range s.args {
			script.WriteString(" '" + ckPsqlArg.Replace(a) + "'")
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

// ckPage returns a list response's items and next_cursor.
func ckPage(t *testing.T, r resp) ([]map[string]any, *string) {
	t.Helper()
	its := items(t, r)
	if next, ok := r.json(t)["next_cursor"].(string); ok {
		return its, &next
	}
	return its, nil
}

// ckWorld is an org with an owner and a staff member, one published event and one ticket
// type, all made through the API.
type ckWorld struct {
	base, org, event, tt string
	owner, staff         string // tokens
}

func ckNewWorld(t *testing.T, base string) ckWorld {
	t.Helper()
	_, _, owner := newUser(t, base)
	_, staffEmail, staff := newUser(t, base)
	w := ckWorld{base: base, owner: owner, staff: staff}
	w.org = createOrg(t, base, owner)["id"].(string)
	addMember(t, base, owner, w.org, staffEmail, "staff")
	w.event, w.tt = w.addEvent(t)
	return w
}

// addEvent creates and publishes another event of w's org with one free ticket type.
func (w ckWorld) addEvent(t *testing.T) (event, tt string) {
	t.Helper()
	org := evOrg{ID: w.org}
	event = evCreateEvent(t, w.base, w.owner, org, nil)["id"].(string)
	tt = evCreateTT(t, w.base, w.owner, org, event, map[string]any{"price_cents": 0, "quantity": 1000})["id"].(string)
	evPublish(t, w.base, w.owner, org, event)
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
