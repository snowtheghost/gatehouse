package httpx

import (
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Wrap adds the outer middleware to the whole router, outermost first:
// logging (one line per request), draining unread request bodies, panic recovery
// (500 JSON, the process keeps running), security headers, and a guard that refuses NUL
// bytes or invalid UTF-8 in the path or query with 400 before any handler (and any SQL)
// sees them.
func Wrap(h http.Handler) http.Handler {
	return logRequests(drainBody(recoverPanics(headers(guardInput(h)))))
}

// maxDrain bounds how much of an unread request body the server reads and discards.
const maxDrain = 16 << 20

// drainBody reads and discards whatever the handler left of the request body (up to
// maxDrain). Without it, a response sent before the body was read (401, 404, or 413 at
// the decode cap) closes the connection mid-upload, and a client that sends the whole
// body before reading gets a connection reset instead of the 4xx.
func drainBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, maxDrain))
	})
}

// NotFoundHandler answers every unknown route with 404 JSON.
func NotFoundHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteErrorCode(w, http.StatusNotFound, "not_found", "route not found")
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// logRequests logs method, path, status and duration. Never the body, headers or query
// string: those can carry passwords, tokens, card numbers or cursors (T10).
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		slog.Info("request", "method", r.Method, "path", r.URL.Path, "status", rec.status,
			"duration_ms", time.Since(start).Milliseconds())
	})
}

func recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				slog.Error("panic", "method", r.Method, "path", r.URL.Path) // value not logged: may hold request data
				WriteErrorCode(w, http.StatusInternalServerError, "internal_error", "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func guardInput(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if bad(r.URL.Path) {
			WriteErrorCode(w, http.StatusBadRequest, "validation_error", "invalid characters in path")
			return
		}
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil { // URL.Query() would silently drop the bad pair (e.g. ?cursor=%zz)
			WriteErrorCode(w, http.StatusBadRequest, "validation_error", "malformed query string")
			return
		}
		for k, vs := range query {
			if bad(k) {
				WriteErrorCode(w, http.StatusBadRequest, "validation_error", "invalid characters in query")
				return
			}
			for _, v := range vs {
				if bad(v) {
					WriteErrorCode(w, http.StatusBadRequest, "validation_error", "invalid characters in query")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func bad(s string) bool { return strings.IndexByte(s, 0) >= 0 || !utf8.ValidString(s) }
