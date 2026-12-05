package teams

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// PG is the Postgres Store. Every value goes through a $n parameter; teamCols and
// memberSelect are constant SQL text.
type PG struct{}

func noRows(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return errNoRows
	}
	return err
}

// The tree lock is a transaction-scoped advisory lock keyed by the org id (a parameter).
func (PG) LockTree(ctx context.Context, q db.Q, orgID string) error {
	_, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('teams:' || $1, 0))`, orgID)
	return err
}

func (PG) LockTreeShared(ctx context.Context, q db.Q, orgID string) error {
	_, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended('teams:' || $1, 0))`, orgID)
	return err
}

func (PG) Tree(ctx context.Context, q db.Q, orgID string) (Tree, error) {
	rows, err := q.Query(ctx, `SELECT id, COALESCE(parent_team_id, '') FROM teams WHERE org_id = $1`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	t := Tree{}
	for rows.Next() {
		var id, parent string
		if err := rows.Scan(&id, &parent); err != nil {
			return nil, err
		}
		t[id] = parent
	}
	return t, rows.Err()
}

// ScopeRows walks down from every team the user belongs to (one recursive CTE). UNION
// drops repeated (team, leads) pairs, so it ends even where subtrees overlap.
func (PG) ScopeRows(ctx context.Context, q db.Q, orgID, userID string) ([]ScopeRow, error) {
	rows, err := q.Query(ctx, `WITH RECURSIVE sub (id, leads) AS (
			SELECT m.team_id, m.role = 'lead' FROM team_members m WHERE m.org_id = $1 AND m.user_id = $2
			UNION
			SELECT c.id, s.leads FROM teams c JOIN sub s ON c.parent_team_id = s.id WHERE c.org_id = $1
		)
		SELECT id, bool_or(leads) FROM sub GROUP BY id`, orgID, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ScopeRow, error) {
		var s ScopeRow
		err := r.Scan(&s.TeamID, &s.Leads)
		return s, err
	})
}

const teamCols = `t.seq, t.id, t.org_id, t.name, t.parent_team_id, t.created_at`

func scanTeam(r pgx.Row) (Team, error) {
	var t Team
	err := r.Scan(&t.Seq, &t.ID, &t.OrgID, &t.Name, &t.ParentTeamID, &t.CreatedAt)
	return t, noRows(err)
}

func (PG) Team(ctx context.Context, q db.Q, orgID, teamID string) (Team, error) {
	return scanTeam(q.QueryRow(ctx, `SELECT `+teamCols+` FROM teams t WHERE t.org_id = $1 AND t.id = $2`, orgID, teamID))
}

func (PG) LockTeam(ctx context.Context, q db.Q, orgID, teamID string) error {
	var id string
	err := q.QueryRow(ctx, `SELECT id FROM teams WHERE org_id = $1 AND id = $2 FOR UPDATE`, orgID, teamID).Scan(&id)
	return noRows(err)
}

func (PG) InsertTeam(ctx context.Context, q db.Q, t Team) (Team, error) {
	return scanTeam(q.QueryRow(ctx, `INSERT INTO teams AS t (id, org_id, name, parent_team_id) VALUES ($1, $2, $3, $4)
		RETURNING `+teamCols, t.ID, t.OrgID, t.Name, t.ParentTeamID))
}

func (PG) UpdateTeam(ctx context.Context, q db.Q, t Team) (Team, error) {
	return scanTeam(q.QueryRow(ctx, `UPDATE teams AS t SET name = $3, parent_team_id = $4
		WHERE t.org_id = $1 AND t.id = $2 RETURNING `+teamCols, t.OrgID, t.ID, t.Name, t.ParentTeamID))
}

// HasChildrenOrEvents reads the events table (never locks it): a cancelled event counts (D17).
func (PG) HasChildrenOrEvents(ctx context.Context, q db.Q, orgID, teamID string) (bool, error) {
	var has bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM teams WHERE org_id = $1 AND parent_team_id = $2)
		OR EXISTS (SELECT 1 FROM events WHERE org_id = $1 AND team_id = $2)`, orgID, teamID).Scan(&has)
	return has, err
}

// DeleteTeam deletes the team; its team_members rows go with it (ON DELETE CASCADE).
func (PG) DeleteTeam(ctx context.Context, q db.Q, orgID, teamID string) error {
	_, err := q.Exec(ctx, `DELETE FROM teams WHERE org_id = $1 AND id = $2`, orgID, teamID)
	return err
}

func (PG) Teams(ctx context.Context, q db.Q, orgID string, after int64, limit int) ([]Team, error) {
	rows, err := q.Query(ctx, `SELECT `+teamCols+` FROM teams t WHERE t.org_id = $1 AND t.seq > $2
		ORDER BY t.seq LIMIT $3`, orgID, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Team, error) { return scanTeam(r) })
}

func (PG) LockOrgMember(ctx context.Context, q db.Q, orgID, userID string) error {
	var id string
	err := q.QueryRow(ctx, `SELECT user_id FROM memberships WHERE org_id = $1 AND user_id = $2 FOR UPDATE`,
		orgID, userID).Scan(&id)
	return noRows(err)
}

func (PG) UserTeams(ctx context.Context, q db.Q, orgID, userID string) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT team_id FROM team_members WHERE org_id = $1 AND user_id = $2`, orgID, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (PG) AddMember(ctx context.Context, q db.Q, orgID, teamID, userID, role string) error {
	_, err := q.Exec(ctx, `INSERT INTO team_members (team_id, org_id, user_id, role) VALUES ($1, $2, $3, $4)`,
		teamID, orgID, userID, role)
	if db.IsUniqueViolation(err, "team_members_pkey") {
		return errAlreadyMember
	}
	return err
}

const memberSelect = `SELECT m.seq, m.role, u.seq, u.id, u.email, u.name, u.created_at
	FROM team_members m JOIN users u ON u.id = m.user_id`

func scanMember(r pgx.Row) (Member, error) {
	var m Member
	err := r.Scan(&m.Seq, &m.Role, &m.User.Seq, &m.User.ID, &m.User.Email, &m.User.Name, &m.User.CreatedAt)
	return m, noRows(err)
}

func (PG) Member(ctx context.Context, q db.Q, orgID, teamID, userID string) (Member, error) {
	return scanMember(q.QueryRow(ctx, memberSelect+` WHERE m.org_id = $1 AND m.team_id = $2 AND m.user_id = $3`,
		orgID, teamID, userID))
}

func (PG) Members(ctx context.Context, q db.Q, orgID, teamID string, after int64, limit int) ([]Member, error) {
	rows, err := q.Query(ctx, memberSelect+` WHERE m.org_id = $1 AND m.team_id = $2 AND m.seq > $3
		ORDER BY m.seq LIMIT $4`, orgID, teamID, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Member, error) { return scanMember(r) })
}

func (PG) RemoveMember(ctx context.Context, q db.Q, orgID, teamID, userID string) error {
	_, err := q.Exec(ctx, `DELETE FROM team_members WHERE org_id = $1 AND team_id = $2 AND user_id = $3`,
		orgID, teamID, userID)
	return err
}
