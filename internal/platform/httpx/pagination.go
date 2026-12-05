package httpx

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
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

// Cursors seals and opens pagination cursors. A cursor is
// base64url(nonce || AES-256-GCM(seq) with the list's path as additional data): the
// internal row number is encrypted under a random nonce, so a cursor reveals nothing (not
// even how many rows other tenants created), and the GCM tag binds it to the path and
// refuses any cursor we didn't issue (T6). The key is derived with HKDF-SHA256 from a
// secret generated once and stored in the database, so cursors survive restarts.
type Cursors struct{ aead cipher.AEAD }

// cursorLen is the decoded length of every cursor: nonce, sealed 8-byte seq, tag.
const cursorLen = 12 + 8 + 16

var errBadCursor = errors.New("bad cursor")

func NewCursors(secret []byte) *Cursors {
	key, err := hkdf.Key(sha256.New, secret, nil, "gatehouse pagination cursor v1", 32)
	if err != nil {
		panic(err) // only for a key length HKDF-SHA256 can't produce; 32 always works
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err) // never: the key is 32 bytes
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(err) // never: AES has a 16-byte block
	}
	return &Cursors{aead: aead}
}

// Sign returns the cursor meaning "items after seq" for the list at path.
func (cs *Cursors) Sign(path string, seq int64) string {
	nonce := make([]byte, cs.aead.NonceSize(), cursorLen)
	_, _ = rand.Read(nonce) // never fails (crypto/rand panics on failure since Go 1.24)
	b := cs.aead.Seal(nonce, nonce, binary.BigEndian.AppendUint64(nil, uint64(seq)), []byte(path))
	return base64.RawURLEncoding.EncodeToString(b)
}

// Verify returns the seq inside cursor, or an error if we didn't issue it for path.
func (cs *Cursors) Verify(path, cursor string) (int64, error) {
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(b) != cursorLen {
		return 0, errBadCursor
	}
	n := cs.aead.NonceSize()
	plain, err := cs.aead.Open(nil, b[:n], b[n:], []byte(path))
	if err != nil || len(plain) != 8 {
		return 0, errBadCursor
	}
	seq := int64(binary.BigEndian.Uint64(plain))
	if seq < 0 {
		return 0, errBadCursor
	}
	return seq, nil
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
