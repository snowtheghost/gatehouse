package orgs

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/identity"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

type Service struct {
	pool  *pgxpool.Pool
	store Store
	users *identity.Service
}

func NewService(pool *pgxpool.Pool, store Store, users *identity.Service) *Service {
	return &Service{pool: pool, store: store, users: users}
}

// MemberRole implements httpx.MembershipFinder: the caller's role in orgID, or 404 when
// the org doesn't exist or the caller isn't a member (indistinguishable, T2).
func (s *Service) MemberRole(ctx context.Context, orgID, userID string) (httpx.Role, error) {
	if !ids.Plausible(orgID) {
		return "", apperr.NotFoundf("organization")
	}
	role, err := s.store.MemberRole(ctx, s.pool, orgID, userID)
	if errors.Is(err, errNoRows) {
		return "", apperr.NotFoundf("organization")
	}
	return httpx.Role(role), err
}

// Create makes an org and its creator's owner membership in one transaction.
// 400 on invalid name or slug, 409 slug_taken.
func (s *Service) Create(ctx context.Context, creatorID, name, slug string) (Org, error) {
	name, slug, err := NewOrg(name, slug)
	if err != nil {
		return Org{}, err
	}
	var o Org
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		o, err = s.store.CreateOrg(ctx, tx, ids.New(ids.Org), name, slug)
		if errors.Is(err, errSlugTaken) {
			return apperr.New(apperr.SlugTaken, "slug is already taken")
		}
		if err != nil {
			return err
		}
		return s.store.AddMember(ctx, tx, o.ID, creatorID, Owner)
	})
	return o, err
}

// OrgsOf lists the orgs userID belongs to, each with its role.
func (s *Service) OrgsOf(ctx context.Context, userID string, after int64, limit int) ([]MyOrg, error) {
	return s.store.OrgsOf(ctx, s.pool, userID, after, limit)
}

// Org returns the org (the pipeline has already proven the caller is a member).
func (s *Service) Org(ctx context.Context, orgID string) (Org, error) {
	o, err := s.store.Org(ctx, s.pool, orgID)
	if errors.Is(err, errNoRows) {
		return o, apperr.NotFoundf("organization")
	}
	return o, err
}

// Members lists the org's members.
func (s *Service) Members(ctx context.Context, orgID string, after int64, limit int) ([]Member, error) {
	return s.store.Members(ctx, s.pool, orgID, after, limit)
}

// Member is the scoped loader for /members/{userId}: 404 unless userID is a member of orgID.
func (s *Service) Member(ctx context.Context, orgID, userID string) (Member, error) {
	if !ids.Plausible(userID) {
		return Member{}, errNotMember()
	}
	m, err := s.store.Member(ctx, s.pool, orgID, userID)
	if errors.Is(err, errNoRows) {
		return m, errNotMember()
	}
	return m, err
}

func errNotMember() error { return apperr.NotFoundf("member") }

// AddMember adds the user with this email, checking in the spec's order (D8): 400 on an
// email that cannot name a user, 404 when no user has it, then 400 on a bad role, then
// 409 already_member whatever their role.
func (s *Service) AddMember(ctx context.Context, orgID, email, role string) (Member, error) {
	if !identity.ValidEmail(email) {
		return Member{}, apperr.Invalid("email must be a valid email address")
	}
	var m Member
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := s.users.UserByEmail(ctx, tx, email)
		if err != nil {
			return err
		}
		r, err := ParseRole(role)
		if err != nil {
			return err
		}
		err = s.store.AddMember(ctx, tx, orgID, u.ID, r)
		if errors.Is(err, errAlreadyMember) {
			return apperr.New(apperr.AlreadyMember, "user is already a member")
		}
		m = Member{User: u, Role: r}
		return err
	})
	return m, err
}

// ChangeRole sets a member's role. The route's loader has already answered 404 for a
// non-member (D8: 404 before 400), so here: 400 on a bad role, 404 if they left
// meanwhile, 409 last_owner.
func (s *Service) ChangeRole(ctx context.Context, orgID, userID, role string) (Member, error) {
	r, err := ParseRole(role)
	if err != nil {
		return Member{}, err
	}
	var m Member
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.checkOwnerRemains(ctx, tx, orgID, userID, r); err != nil {
			return err
		}
		if err := s.store.SetRole(ctx, tx, orgID, userID, r); err != nil {
			return err
		}
		var err error
		m, err = s.store.Member(ctx, tx, orgID, userID)
		return err
	})
	return m, err
}

// RemoveMember removes a member. 404 if not a member, 409 last_owner.
func (s *Service) RemoveMember(ctx context.Context, orgID, userID string) error {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.checkOwnerRemains(ctx, tx, orgID, userID, ""); err != nil {
			return err
		}
		return s.store.RemoveMember(ctx, tx, orgID, userID)
	})
}

// checkOwnerRemains locks the org's owner rows, then the target's row (always in this
// order, so concurrent changes queue instead of deadlocking), and applies the last-owner
// rule to the locked rows. Two owners demoting each other at once serialize here: the
// second sees only one owner left and gets 409 last_owner.
func (s *Service) checkOwnerRemains(ctx context.Context, tx pgx.Tx, orgID, userID string, to Role) error {
	owners, err := s.store.LockOwners(ctx, tx, orgID)
	if err != nil {
		return err
	}
	from, err := s.store.LockMember(ctx, tx, orgID, userID)
	if errors.Is(err, errNoRows) {
		return errNotMember()
	}
	if err != nil {
		return err
	}
	return ownerRemains(owners, userID, from, to)
}
