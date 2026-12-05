package orgs

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// PG is the Postgres Store.
type PG struct{}

func noRows(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return errNoRows
	}
	return err
}

func (PG) MemberRole(ctx context.Context, q db.Q, orgID, userID string) (Role, error) {
	var role Role
	err := q.QueryRow(ctx, `SELECT role FROM memberships WHERE org_id = $1 AND user_id = $2`, orgID, userID).Scan(&role)
	return role, noRows(err)
}

const orgCols = `o.seq, o.id, o.name, o.slug, o.created_at`

func orgFields(o *Org) []any { return []any{&o.Seq, &o.ID, &o.Name, &o.Slug, &o.CreatedAt} }

func (PG) CreateOrg(ctx context.Context, q db.Q, id, name, slug string) (Org, error) {
	var o Org
	err := q.QueryRow(ctx, `INSERT INTO orgs AS o (id, name, slug) VALUES ($1, $2, $3) RETURNING `+orgCols,
		id, name, slug).Scan(orgFields(&o)...)
	if db.IsUniqueViolation(err, "orgs_slug_key") {
		return o, errSlugTaken
	}
	return o, err
}

func (PG) Org(ctx context.Context, q db.Q, orgID string) (Org, error) {
	var o Org
	err := q.QueryRow(ctx, `SELECT `+orgCols+` FROM orgs o WHERE o.id = $1`, orgID).Scan(orgFields(&o)...)
	return o, noRows(err)
}

func (PG) OrgsOf(ctx context.Context, q db.Q, userID string, after int64, limit int) ([]MyOrg, error) {
	rows, err := q.Query(ctx, `SELECT `+orgCols+`, m.role FROM memberships m JOIN orgs o ON o.id = m.org_id
		WHERE m.user_id = $1 AND o.seq > $2 ORDER BY o.seq LIMIT $3`, userID, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (MyOrg, error) {
		var o MyOrg
		err := r.Scan(append(orgFields(&o.Org), &o.Role)...)
		return o, err
	})
}

func (PG) AddMember(ctx context.Context, q db.Q, orgID, userID string, role Role) error {
	_, err := q.Exec(ctx, `INSERT INTO memberships (org_id, user_id, role) VALUES ($1, $2, $3)`, orgID, userID, role)
	if db.IsUniqueViolation(err, "memberships_pkey") {
		return errAlreadyMember
	}
	return err
}

const memberSelect = `SELECT m.seq, m.role, u.seq, u.id, u.email, u.name, u.created_at
	FROM memberships m JOIN users u ON u.id = m.user_id`

func scanMember(r pgx.Row) (Member, error) {
	var m Member
	err := r.Scan(&m.Seq, &m.Role, &m.User.Seq, &m.User.ID, &m.User.Email, &m.User.Name, &m.User.CreatedAt)
	return m, err
}

func (PG) Member(ctx context.Context, q db.Q, orgID, userID string) (Member, error) {
	m, err := scanMember(q.QueryRow(ctx, memberSelect+` WHERE m.org_id = $1 AND m.user_id = $2`, orgID, userID))
	return m, noRows(err)
}

func (PG) Members(ctx context.Context, q db.Q, orgID string, after int64, limit int) ([]Member, error) {
	rows, err := q.Query(ctx, memberSelect+` WHERE m.org_id = $1 AND m.seq > $2 ORDER BY m.seq LIMIT $3`, orgID, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Member, error) { return scanMember(r) })
}

func (PG) LockOwners(ctx context.Context, q db.Q, orgID string) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT user_id FROM memberships WHERE org_id = $1 AND role = 'owner'
		ORDER BY user_id COLLATE "C" FOR UPDATE`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (PG) LockMember(ctx context.Context, q db.Q, orgID, userID string) (Role, error) {
	var role Role
	err := q.QueryRow(ctx, `SELECT role FROM memberships WHERE org_id = $1 AND user_id = $2 FOR UPDATE`,
		orgID, userID).Scan(&role)
	return role, noRows(err)
}

func (PG) SetRole(ctx context.Context, q db.Q, orgID, userID string, role Role) error {
	_, err := q.Exec(ctx, `UPDATE memberships SET role = $3 WHERE org_id = $1 AND user_id = $2`, orgID, userID, role)
	return err
}

func (PG) RemoveMember(ctx context.Context, q db.Q, orgID, userID string) error {
	_, err := q.Exec(ctx, `DELETE FROM memberships WHERE org_id = $1 AND user_id = $2`, orgID, userID)
	return err
}
