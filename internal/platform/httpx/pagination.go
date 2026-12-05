package httpx

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strconv"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

// Page limits from the spec.
const (
	DefaultLimit = 50
	MaxLimit     = 100
)

// Cursors signs and checks pagination cursors. A cursor is base64url(seq || HMAC(secret,
// path || seq)[:16]): opaque, bound to the list's path, and refused if we didn't issue it (T6).
// The secret is generated once and stored in the database, so cursors survive restarts.
type Cursors struct{ secret []byte }

func NewCursors(secret []byte) *Cursors { return &Cursors{secret: secret} }

func (cs *Cursors) mac(path string, seq uint64) []byte {
	m := hmac.New(sha256.New, cs.secret)
	m.Write([]byte(path))
	m.Write([]byte{0})
	_ = binary.Write(m, binary.BigEndian, seq)
	return m.Sum(nil)[:16]
}

// Sign returns the cursor meaning "items after seq" for the list at path.
func (cs *Cursors) Sign(path string, seq int64) string {
	b := binary.BigEndian.AppendUint64(nil, uint64(seq))
	return base64.RawURLEncoding.EncodeToString(append(b, cs.mac(path, uint64(seq))...))
}

// Verify returns the seq inside cursor, or an error if we didn't issue it for path.
func (cs *Cursors) Verify(path, cursor string) (int64, error) {
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(b) != 24 {
		return 0, errors.New("bad cursor")
	}
	seq := binary.BigEndian.Uint64(b[:8])
	if !hmac.Equal(b[8:], cs.mac(path, seq)) || int64(seq) < 0 {
		return 0, errors.New("bad cursor")
	}
	return int64(seq), nil
}

// PageReq is a parsed ?limit=&cursor=. Stores query
//
//	... AND seq > $after ORDER BY seq LIMIT $fetch
//
// with After and Fetch() (one extra row tells whether there is a next page).
type PageReq struct {
	Limit int
	After int64 // 0 = from the start (seq starts at 1)
	path  string
}

// Fetch is the LIMIT to use in SQL: Limit + 1.
func (p PageReq) Fetch() int { return p.Limit + 1 }

// Page is the body of every list response. Embed it in a struct to add fields
// (e.g. the ledger's summary); encoding/json promotes its fields.
type Page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// PageParams parses ?limit= (default 50, over 100 means 100, under 1 or not a number is
// 400) and ?cursor= (400 unless we issued it for this path). Call it in the handler's
// 400 step, after the pipeline's 401/404/403 checks.
func (c *Ctx) PageParams() (PageReq, error) {
	q := c.R.URL.Query()
	req := PageReq{Limit: DefaultLimit, path: c.R.URL.Path}
	if v := q.Get("limit"); v != "" || q.Has("limit") {
		n, err := strconv.Atoi(v)
		var ne *strconv.NumError
		switch {
		case err == nil:
		case errors.As(err, &ne) && ne.Err == strconv.ErrRange && n > 0:
			n = MaxLimit
		default:
			return req, apperr.Invalid("limit must be an integer from 1")
		}
		if n < 1 {
			return req, apperr.Invalid("limit must be an integer from 1")
		}
		req.Limit = min(n, MaxLimit)
	}
	if q.Has("cursor") {
		seq, err := c.p.cursors.Verify(req.path, q.Get("cursor"))
		if err != nil {
			return req, apperr.Invalid("invalid cursor")
		}
		req.After = seq
	}
	return req, nil
}

// NewPage builds the response from rows fetched with req.Fetch() (oldest first).
// seq returns each row's internal seq; it is used only to sign next_cursor.
func NewPage[T any](c *Ctx, req PageReq, rows []T, seq func(T) int64) Page[T] {
	p := Page[T]{Items: rows}
	if len(rows) > req.Limit {
		p.Items = rows[:req.Limit]
		cur := c.p.cursors.Sign(req.path, seq(p.Items[req.Limit-1]))
		p.NextCursor = &cur
	}
	if p.Items == nil {
		p.Items = []T{}
	}
	return p
}
