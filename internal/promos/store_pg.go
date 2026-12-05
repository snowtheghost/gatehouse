package promos

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// PG is the Postgres Store. Every value in every query is a $n parameter; promoCols is a
// constant column list concatenated into the queries.
type PG struct{}

const promoCols = `p.seq, p.id, p.org_id, p.event_id, p.code, p.discount_type, p.discount_value, p.max_redemptions,
	p.ticket_type_ids, p.starts_at, p.ends_at, p.active, p.created_at`

// redemptionCount is a constant scalar subquery: the redemptions of p (no locking query
// uses it, see Lock).
const redemptionCount = `(SELECT count(*) FROM promo_redemptions r WHERE r.promo_id = p.id)`

func scanPromo(row pgx.Row, extra ...any) (Promo, error) {
	var p Promo
	err := row.Scan(append([]any{&p.Seq, &p.ID, &p.OrgID, &p.EventID, &p.Code, &p.DiscountType, &p.DiscountValue,
		&p.MaxRedemptions, &p.TicketTypeIDs, &p.StartsAt, &p.EndsAt, &p.Active, &p.CreatedAt}, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, errNoRows
	}
	if p.TicketTypeIDs == nil {
		p.TicketTypeIDs = []string{}
	}
	return p, err
}

func (PG) Insert(ctx context.Context, q db.Q, p Promo) (Promo, error) {
	out, err := scanPromo(q.QueryRow(ctx, `INSERT INTO promo_codes AS p (id, org_id, event_id, code, discount_type,
			discount_value, max_redemptions, ticket_type_ids, starts_at, ends_at, active)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING `+promoCols,
		p.ID, p.OrgID, p.EventID, p.Code, p.DiscountType, p.DiscountValue, p.MaxRedemptions, p.TicketTypeIDs,
		p.StartsAt, p.EndsAt, p.Active))
	if db.IsUniqueViolation(err, "promo_codes_event_id_code_key") {
		return out, errCodeTaken
	}
	return out, err
}

func (PG) Promo(ctx context.Context, q db.Q, orgID, eventID, promoID string) (Promo, error) {
	var n int64
	p, err := scanPromo(q.QueryRow(ctx, `SELECT `+promoCols+`, `+redemptionCount+` FROM promo_codes p
		WHERE p.org_id = $1 AND p.event_id = $2 AND p.id = $3`, orgID, eventID, promoID), &n)
	p.Redemptions = n
	return p, err
}

func (PG) ByCode(ctx context.Context, q db.Q, orgID, eventID, code string) (Promo, error) {
	return scanPromo(q.QueryRow(ctx, `SELECT `+promoCols+` FROM promo_codes p
		WHERE p.org_id = $1 AND p.event_id = $2 AND p.code = $3`, orgID, eventID, code))
}

// Lock: the count is a SECOND statement on purpose. Under READ COMMITTED a statement reads
// from a snapshot taken when it starts; a SELECT that waited for this row lock would count
// with the snapshot from before the wait and miss the redemption the previous holder just
// committed (it inserted a redemption row, it did not update this row, so Postgres does not
// re-read anything). The next statement starts after the lock is ours and sees every
// committed redemption: the count is exact while we hold the lock, because every redemption
// insert and delete happens under it.
func (PG) Lock(ctx context.Context, q db.Q, orgID, promoID string) (Promo, error) {
	p, err := scanPromo(q.QueryRow(ctx, `SELECT `+promoCols+` FROM promo_codes p
		WHERE p.org_id = $1 AND p.id = $2 FOR UPDATE`, orgID, promoID))
	if err != nil {
		return p, err
	}
	err = q.QueryRow(ctx, `SELECT count(*) FROM promo_redemptions WHERE promo_id = $1`, p.ID).Scan(&p.Redemptions)
	return p, err
}

func (PG) Update(ctx context.Context, q db.Q, orgID string, p Promo) (Promo, error) {
	return scanPromo(q.QueryRow(ctx, `UPDATE promo_codes AS p SET max_redemptions = $3, ends_at = $4, active = $5
		WHERE p.org_id = $1 AND p.id = $2 RETURNING `+promoCols, orgID, p.ID, p.MaxRedemptions, p.EndsAt, p.Active))
}

func (PG) List(ctx context.Context, q db.Q, orgID, eventID string, after int64, limit int) ([]Promo, error) {
	rows, err := q.Query(ctx, `SELECT `+promoCols+`, `+redemptionCount+` FROM promo_codes p
		WHERE p.org_id = $1 AND p.event_id = $2 AND p.seq > $3 ORDER BY p.seq LIMIT $4`, orgID, eventID, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Promo, error) {
		var n int64
		p, err := scanPromo(r, &n)
		p.Redemptions = n
		return p, err
	})
}

// The redemption queries reach promo_redemptions through promo_codes, so the org id scopes
// every one of them.

func (PG) HasRedeemed(ctx context.Context, q db.Q, orgID, promoID, userID string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM promo_redemptions r JOIN promo_codes p ON p.id = r.promo_id
		WHERE p.org_id = $1 AND r.promo_id = $2 AND r.user_id = $3)`, orgID, promoID, userID).Scan(&ok)
	return ok, err
}

func (PG) InsertRedemption(ctx context.Context, q db.Q, orgID, promoID, userID, orderID string) error {
	tag, err := q.Exec(ctx, `INSERT INTO promo_redemptions (promo_id, user_id, order_id)
		SELECT p.id, $3, $4 FROM promo_codes p WHERE p.org_id = $1 AND p.id = $2`, orgID, promoID, userID, orderID)
	if db.IsUniqueViolation(err, "promo_redemptions_pkey") {
		return errAlreadyTaken
	}
	if err == nil && tag.RowsAffected() != 1 {
		return errNoRows
	}
	return err
}

func (PG) RedemptionOf(ctx context.Context, q db.Q, orgID, orderID string) (string, error) {
	var id string
	err := q.QueryRow(ctx, `SELECT r.promo_id FROM promo_redemptions r JOIN promo_codes p ON p.id = r.promo_id
		WHERE p.org_id = $1 AND r.order_id = $2`, orgID, orderID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errNoRows
	}
	return id, err
}

func (PG) DeleteRedemption(ctx context.Context, q db.Q, orgID, orderID string) error {
	_, err := q.Exec(ctx, `DELETE FROM promo_redemptions r USING promo_codes p
		WHERE p.id = r.promo_id AND p.org_id = $1 AND r.order_id = $2`, orgID, orderID)
	return err
}

func (PG) LockEventCodes(ctx context.Context, q db.Q, orgID, eventID string) error {
	_, err := q.Exec(ctx, `SELECT id FROM promo_codes WHERE org_id = $1 AND event_id = $2 ORDER BY id COLLATE "C" FOR UPDATE`,
		orgID, eventID)
	return err
}

// DeletePendingRedemptions: the caller (event cancel) holds every order of the event FOR
// UPDATE, so status = 'pending' is exact here.
func (PG) DeletePendingRedemptions(ctx context.Context, q db.Q, orgID, eventID string) error {
	_, err := q.Exec(ctx, `DELETE FROM promo_redemptions r USING orders o, promo_codes p
		WHERE r.order_id = o.id AND p.id = r.promo_id AND o.org_id = $1 AND o.event_id = $2 AND p.org_id = $1
		AND o.status = 'pending'`, orgID, eventID)
	return err
}
