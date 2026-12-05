// Command receiver is a test-only webhook receiver, started by e2e/compose.webhooks.yml and
// never by docker-compose.yml. The last path segment is its plan: comma-separated answers to
// the 1st, 2nd, ... request on that path (a status code, or "sleep" for 200 after 7 s, past
// the app's 5 s limit); after the plan it answers 200. A 3xx points Location at
// /redirected<path>. Every request is printed to stdout as one JSON line, which the e2e
// tests read with `docker logs`.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

func main() {
	var mu sync.Mutex
	seen := map[string]int{}
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		line, _ := json.Marshal(map[string]any{
			"method": r.Method, "path": r.URL.Path, "content_type": r.Header.Get("Content-Type"),
			"timestamp": r.Header.Get("X-Gatehouse-Timestamp"), "signature": r.Header.Get("X-Gatehouse-Signature"),
			"body": body, "at_ms": time.Now().UnixMilli(),
		})
		mu.Lock()
		n := seen[r.URL.Path]
		seen[r.URL.Path]++
		fmt.Println(string(line))
		mu.Unlock()

		step := "200"
		if plan := strings.Split(path.Base(r.URL.Path), ","); n < len(plan) {
			step = plan[n]
		}
		if step == "sleep" {
			time.Sleep(7 * time.Second)
			step = "200"
		}
		code, err := strconv.Atoi(step)
		if err != nil || code < 200 || code > 599 {
			code = 200
		}
		if code >= 300 && code < 400 {
			w.Header().Set("Location", "/redirected"+r.URL.Path)
		}
		w.WriteHeader(code)
	})
	srv := &http.Server{Addr: ":8080", ReadHeaderTimeout: 5 * time.Second}
	if err := srv.ListenAndServe(); err != nil {
		panic(err)
	}
}
