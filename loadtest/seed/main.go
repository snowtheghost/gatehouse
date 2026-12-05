// Command seed builds the dataset the spec's latency requirement is measured on, through the
// API: one org with 100 published events, 10,000 tickets and 5,000 payment ledger entries.
// Each event gets one ticket type, 50 complimentary tickets by CSV import and 50 paid
// one-ticket orders (5,000 orders, so 5,000 payment entries). It writes the ids and tokens
// the load runner needs to -out.
//
// Until piece 5 (pay) is merged, pass -pay-sql with a shell command that runs psql on the
// app's database: the seeder pipes pay.sql into it instead of calling the pay route.
//
//	go run ./loadtest/seed -url http://localhost:8080
//	go run ./loadtest/seed -pay-sql 'docker compose exec -T db psql -U gatehouse -d gatehouse'
package main

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/snowtheghost/gatehouse/loadtest/dataset"
)

// The dataset from the spec: 100 events, 10,000 tickets, 5,000 ledger entries.
const (
	numEvents       = 100
	compsPerEvent   = 50 // CSV-imported complimentary tickets
	ordersPerEvent  = 50 // paid one-ticket orders: one ticket and one payment entry each
	numBuyers       = 50
	workers         = 16
	priceCents      = 2500
	ticketsPerType  = 1000000 // room for the orders the load run creates
	successCardTest = "4242424242424242"
)

//go:embed pay.sql
var paySQL string

var client = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: workers}}

func main() {
	base := flag.String("url", envOr("GATEHOUSE_URL", "http://localhost:8080"), "app base URL")
	out := flag.String("out", "loadtest/seed.json", "where to write the dataset for the load runner")
	paySQLCmd := flag.String("pay-sql", "", "shell command running psql on the app's db; pays orders with pay.sql instead of the API (until piece 5 is merged)")
	flag.Parse()
	api := api{base: strings.TrimRight(*base, "/")}
	start := time.Now()
	step := func(what string) { log.Printf("%6.1fs %s", time.Since(start).Seconds(), what) }

	var d dataset.Dataset
	owner, err := api.register("owner")
	check(err)
	d.OwnerToken = owner
	var org struct {
		Org struct{ ID, Slug string } `json:"org"`
	}
	slug := "load-" + strings.ToLower(rand.Text()[:10])
	check(api.do("POST", "/api/orgs", owner, map[string]any{"name": "Load test", "slug": slug}, 201, &org))
	d.OrgID, d.OrgSlug = org.Org.ID, org.Org.Slug
	step("org " + d.OrgSlug)

	d.BuyerTokens = make([]string, numBuyers)
	check(parallel(numBuyers, func(i int) (err error) {
		d.BuyerTokens[i], err = api.register(fmt.Sprintf("buyer%d", i))
		return err
	}))
	step(fmt.Sprintf("%d buyers", numBuyers))

	d.Events = make([]dataset.Event, numEvents)
	check(parallel(numEvents, func(i int) (err error) {
		d.Events[i], err = api.event(d.OrgID, owner, i)
		return err
	}))
	step(fmt.Sprintf("%d published events with %d complimentary tickets each", numEvents, compsPerEvent))

	d.OrderIDs = make([]string, numEvents*ordersPerEvent)
	check(parallel(len(d.OrderIDs), func(i int) error {
		var res struct{ Order struct{ ID string } }
		ev := d.Events[i/ordersPerEvent]
		body := map[string]any{"items": []map[string]any{{"ticket_type_id": ev.TicketTypeID, "quantity": 1}}}
		if err := api.doKey("POST", "/api/events/"+ev.ID+"/orders", d.BuyerTokens[i%numBuyers], rand.Text(), body, 201, &res); err != nil {
			return err
		}
		d.OrderIDs[i] = res.Order.ID
		return nil
	}))
	step(fmt.Sprintf("%d orders", len(d.OrderIDs)))

	if *paySQLCmd != "" {
		check(payWithSQL(*paySQLCmd, d.OrgID))
	} else {
		check(parallel(len(d.OrderIDs), func(i int) error {
			return api.do("POST", "/api/orders/"+d.OrderIDs[i]+"/pay", d.BuyerTokens[i%numBuyers],
				map[string]any{"card_number": successCardTest}, 200, nil)
		}))
	}
	step(fmt.Sprintf("%d orders paid", len(d.OrderIDs)))

	check(dataset.Write(*out, d))
	step("wrote " + *out)
}

// payWithSQL pipes pay.sql for orgID into cmd (a psql reading stdin). The id comes from
// our own API response; it is checked against the id alphabet before it goes into \set.
func payWithSQL(cmd, orgID string) error {
	if !regexp.MustCompile(`^[a-z0-9_]{1,64}$`).MatchString(orgID) {
		return fmt.Errorf("unexpected org id %q", orgID)
	}
	c := exec.Command("sh", "-c", cmd)
	c.Stdin = strings.NewReader(`\set org ` + orgID + "\n" + paySQL)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	return c.Run()
}

type api struct{ base string }

// register creates a throwaway user with a random password and returns its token.
func (a api) register(who string) (string, error) {
	var res struct{ Token string }
	email := fmt.Sprintf("%s-%s@example.com", who, strings.ToLower(rand.Text()[:12]))
	err := a.do("POST", "/api/auth/register", "", map[string]any{"email": email, "password": rand.Text(), "name": "Load " + who}, 201, &res)
	return res.Token, err
}

// event creates event i with one ticket type, publishes it and imports its complimentary tickets.
func (a api) event(orgID, token string, i int) (dataset.Event, error) {
	var ev struct{ Event struct{ ID string } }
	var tt struct {
		TicketType struct{ ID string } `json:"ticket_type"`
	}
	p := "/api/orgs/" + orgID + "/events"
	if err := a.do("POST", p, token, map[string]any{"title": fmt.Sprintf("Load event %d", i), "description": "Seeded for the p95 run",
		"timezone": "UTC", "starts_at_local": "2027-06-01T19:00", "ends_at_local": "2027-06-01T23:00"}, 201, &ev); err != nil {
		return dataset.Event{}, err
	}
	p += "/" + ev.Event.ID
	if err := a.do("POST", p+"/ticket-types", token, map[string]any{"name": "General", "price_cents": priceCents,
		"quantity": ticketsPerType, "max_per_order": 10}, 201, &tt); err != nil {
		return dataset.Event{}, err
	}
	if err := a.do("POST", p+"/publish", token, nil, 200, nil); err != nil {
		return dataset.Event{}, err
	}
	var csv bytes.Buffer
	csv.WriteString("email,name,ticket_type\n")
	for j := range compsPerEvent {
		fmt.Fprintf(&csv, "guest-%d-%d@example.com,Guest %d-%d,General\n", i, j, i, j)
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "attendees.csv") // writes to a bytes.Buffer, cannot fail
	fw.Write(csv.Bytes())
	mw.Close()
	var imp struct {
		Imported int `json:"imported"`
	}
	if err := a.send("POST", p+"/attendees/import", token, "", mw.FormDataContentType(), &body, 200, &imp); err != nil {
		return dataset.Event{}, err
	}
	if imp.Imported != compsPerEvent {
		return dataset.Event{}, fmt.Errorf("event %d: imported %d of %d", i, imp.Imported, compsPerEvent)
	}
	return dataset.Event{ID: ev.Event.ID, TicketTypeID: tt.TicketType.ID}, nil
}

func (a api) do(method, path, token string, body any, want int, out any) error {
	return a.doKey(method, path, token, "", body, want, out)
}

func (a api) doKey(method, path, token, key string, body any, want int, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	return a.send(method, path, token, key, "application/json", r, want, out)
}

func (a api) send(method, path, token, key, ctype string, body io.Reader, want int, out any) error {
	req, err := http.NewRequest(method, a.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", ctype)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode != want {
		return fmt.Errorf("%s %s: %d %s", method, path, res.StatusCode, b) // error bodies only; never a token
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

// parallel runs fn(0..n-1) on `workers` goroutines and returns the first error.
func parallel(n int, fn func(i int) error) error {
	jobs := make(chan int)
	var mu sync.Mutex
	var errs []error
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for i := range jobs {
				if err := fn(i); err != nil {
					mu.Lock()
					errs = append(errs, err)
					mu.Unlock()
				}
			}
		})
	}
	for i := range n {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	if len(errs) > 0 {
		return fmt.Errorf("%d of %d failed, first: %w", len(errs), n, errs[0])
	}
	return nil
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
