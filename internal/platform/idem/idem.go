// Package idem implements Idempotency-Key handling for order creation and refunds (T12).
//
// Use, inside ONE transaction that also does the work:
//
//	if !idem.ValidKey(key) { return 400 }
//	hash := idem.Hash(canonicalRequest)      // canonical: lines merged and sorted, etc.
//	replay, err := idem.Begin(ctx, tx, userID, "orders", key, hash)
//	if err != nil { return err }               // 409 idempotency_conflict, or a DB error
//	if replay != nil { return replay }         // same key + same request: send replay.Status, replay.Body as is
//	... do the work, build the response ...
//	err = idem.Save(ctx, tx, userID, "orders", key, 201, body)
//
// Begin inserts the key row first. A concurrent request with the same key blocks on the
// unique index until the first transaction ends: if it committed, the second one reads the
// stored response; if it rolled back (the request failed), the second one claims the key.
// A failed request returns an error, its transaction rolls back, and the key stays unused.
package idem

import (
	"context"
	"crypto/sha256"
	"encoding/json"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// ValidKey reports whether k is 1 to 255 printable ASCII characters.
func ValidKey(k string) bool {
	if len(k) < 1 || len(k) > 255 {
		return false
	}
	for i := 0; i < len(k); i++ {
		if k[i] < 0x20 || k[i] > 0x7e {
			return false
		}
	}
	return true
}

// Hash returns sha256 of the JSON encoding of canonical. The caller makes the request
// canonical first (so equivalent requests hash the same).
func Hash(canonical any) []byte {
	b, _ := json.Marshal(canonical)
	s := sha256.Sum256(b)
	return s[:]
}

// Replay is a stored response to send again unchanged.
type Replay struct {
	Status int
	Body   []byte
}

// Begin claims (userID, scope, key) in tx. It returns (nil, nil) when the key is new,
// (*Replay, nil) when the same request already succeeded, and 409 idempotency_conflict
// when the key was used with a different request.
func Begin(ctx context.Context, tx db.Q, userID, scope, key string, hash []byte) (*Replay, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO idempotency_keys (user_id, scope, key, request_hash)
		VALUES ($1, $2, $3, $4) ON CONFLICT (user_id, scope, key) DO NOTHING`, userID, scope, key, hash)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 1 {
		return nil, nil
	}
	var stored []byte
	var status *int
	var body []byte
	if err := tx.QueryRow(ctx, `SELECT request_hash, status_code, response_body FROM idempotency_keys
		WHERE user_id = $1 AND scope = $2 AND key = $3`, userID, scope, key).Scan(&stored, &status, &body); err != nil {
		return nil, err
	}
	if string(stored) != string(hash) || status == nil {
		return nil, apperr.New(apperr.IdempotencyConflict, "Idempotency-Key was already used with a different request")
	}
	return &Replay{Status: *status, Body: body}, nil
}

// Save stores the response for a key claimed by Begin in the same transaction.
func Save(ctx context.Context, tx db.Q, userID, scope, key string, status int, body []byte) error {
	_, err := tx.Exec(ctx, `UPDATE idempotency_keys SET status_code = $4, response_body = $5
		WHERE user_id = $1 AND scope = $2 AND key = $3`, userID, scope, key, status, body)
	return err
}
