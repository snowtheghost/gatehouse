// Command run measures the spec's latency requirement: 50 concurrent clients for 60 s over
// the routes it names, on the org the seeder built. Each client cycles through the routes
// with random ids from the dataset. It prints p50/p95/p99 per route and exits 1 if any
// route's p95 is 500 ms or more, or any request got an unexpected status.
//
//	go run ./loadtest/run -url http://localhost:8080 -ledger
package main

import (
	"bytes"
	"crypto/rand"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	mrand "math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/snowtheghost/gatehouse/loadtest/dataset"
)

const limit = 500 * time.Millisecond // the spec's p95 bound

type route struct {
	name string
	want int
	req  func(d dataset.Dataset, base string) *http.Request
}

func get(path, token string) *http.Request {
	r, _ := http.NewRequest("GET", path, nil) // a URL built from our own ids; it always parses
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func pick[T any](s []T) T { return s[mrand.IntN(len(s))] }

// The routes from the spec, list routes at their default limit (no ?limit=).
var routes = []route{
	{"GET /api/events", 200, func(d dataset.Dataset, b string) *http.Request { return get(b+"/api/events", "") }},
	{"GET /api/events?org=", 200, func(d dataset.Dataset, b string) *http.Request {
		return get(b+"/api/events?org="+d.OrgSlug, "")
	}},
	{"GET /api/events/{id}", 200, func(d dataset.Dataset, b string) *http.Request {
		return get(b+"/api/events/"+pick(d.Events).ID, "")
	}},
	{"GET /api/orders/{id}", 200, func(d dataset.Dataset, b string) *http.Request {
		return get(b+"/api/orders/"+pick(d.OrderIDs), d.OwnerToken)
	}},
	{"GET /api/orgs/{id}/orders", 200, func(d dataset.Dataset, b string) *http.Request {
		return get(b+"/api/orgs/"+d.OrgID+"/orders", d.OwnerToken)
	}},
	{"GET /api/orgs/{id}/events/{id}/attendees", 200, func(d dataset.Dataset, b string) *http.Request {
		return get(b+"/api/orgs/"+d.OrgID+"/events/"+pick(d.Events).ID+"/attendees", d.OwnerToken)
	}},
	{"POST /api/events/{id}/orders", 201, func(d dataset.Dataset, b string) *http.Request {
		ev := pick(d.Events)
		body := `{"items":[{"ticket_type_id":"` + ev.TicketTypeID + `","quantity":1}]}` // our own ids: [a-z0-9_] only
		r, _ := http.NewRequest("POST", b+"/api/events/"+ev.ID+"/orders", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+pick(d.BuyerTokens))
		r.Header.Set("Idempotency-Key", rand.Text())
		return r
	}},
}

// ledger is piece 6's route; -ledger adds it once that piece is deployed.
var ledger = route{"GET /api/orgs/{id}/ledger", 200, func(d dataset.Dataset, b string) *http.Request {
	return get(b+"/api/orgs/"+d.OrgID+"/ledger", d.OwnerToken)
}}

type sample struct {
	route  int
	took   time.Duration
	status int // 0 when the request failed without a response
}

func main() {
	base := flag.String("url", envOr("GATEHOUSE_URL", "http://localhost:8080"), "app base URL")
	data := flag.String("data", "loadtest/seed.json", "dataset written by the seeder")
	clients := flag.Int("clients", 50, "concurrent clients")
	dur := flag.Duration("duration", 60*time.Second, "how long to run")
	withLedger := flag.Bool("ledger", false, "also measure GET /api/orgs/{id}/ledger (piece 6)")
	only := flag.String("only", "", "measure only the routes whose name contains this, e.g. \"POST\"")
	flag.Parse()
	d, err := dataset.Read(*data)
	if err != nil {
		log.Fatal(err)
	}
	rs := routes
	if *withLedger {
		rs = append(rs, ledger)
	}
	rs = slices.DeleteFunc(slices.Clone(rs), func(r route) bool { return !strings.Contains(r.name, *only) })
	if len(rs) == 0 {
		log.Fatalf("no route matches -only %q", *only)
	}
	b := strings.TrimRight(*base, "/")
	hc := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: *clients}}

	// Each client keeps its own samples; they are merged after the run (no lock on the hot path).
	all := make([][]sample, *clients)
	deadline := time.Now().Add(*dur)
	var wg sync.WaitGroup
	for c := range *clients {
		wg.Go(func() {
			for i := c; time.Now().Before(deadline); i++ {
				ri := i % len(rs)
				req := rs[ri].req(d, b)
				t0 := time.Now()
				res, err := hc.Do(req)
				s := sample{route: ri}
				if err == nil {
					_, _ = io.Copy(io.Discard, res.Body)
					res.Body.Close()
					s.status = res.StatusCode
				}
				s.took = time.Since(t0)
				all[c] = append(all[c], s)
			}
		})
	}
	wg.Wait()

	per := make([][]time.Duration, len(rs))
	bad := make([]map[int]int, len(rs))
	for _, ss := range all {
		for _, s := range ss {
			per[s.route] = append(per[s.route], s.took)
			if s.status != rs[s.route].want {
				if bad[s.route] == nil {
					bad[s.route] = map[int]int{}
				}
				bad[s.route][s.status]++
			}
		}
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "%d clients, %s, %s\n\n", *clients, *dur, b)
	fmt.Fprintf(&out, "| %-40s | %7s | %8s | %8s | %8s | %s\n", "route", "n", "p50 ms", "p95 ms", "p99 ms", "unexpected status")
	fail := false
	for i, r := range rs {
		ts := per[i]
		slices.Sort(ts)
		p95 := pct(ts, 0.95)
		ok := len(ts) > 0 && p95 < limit && len(bad[i]) == 0
		fail = fail || !ok
		statuses := "-"
		if len(bad[i]) > 0 {
			statuses = fmt.Sprint(bad[i])
		}
		fmt.Fprintf(&out, "| %-40s | %7d | %8.1f | %8.1f | %8.1f | %s\n", r.name, len(ts), ms(pct(ts, 0.50)), ms(p95), ms(pct(ts, 0.99)), statuses)
	}
	os.Stdout.Write(out.Bytes())
	if fail {
		fmt.Println("\nFAIL: a p95 is >= 500 ms, a route got no samples, or a request got an unexpected status (0 = no response)")
		os.Exit(1)
	}
	fmt.Println("\nPASS: every p95 < 500 ms")
}

// pct is the nearest-rank percentile of sorted ts.
func pct(ts []time.Duration, p float64) time.Duration {
	if len(ts) == 0 {
		return 0
	}
	return ts[max(0, int(math.Ceil(float64(len(ts))*p))-1)]
}

func ms(t time.Duration) float64 { return float64(t.Microseconds()) / 1000 }

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
