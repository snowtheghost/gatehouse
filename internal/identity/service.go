package identity

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

// Service holds the identity use cases.
type Service struct {
	pool      *pgxpool.Pool
	store     Store
	dummyHash string // verified against when the email is unknown, so login takes the same time (T8)
}

func NewService(pool *pgxpool.Pool, store Store) *Service {
	return &Service{pool: pool, store: store, dummyHash: HashPassword(string(ids.Secret(16)))}
}

// HashToken is how a bearer token is stored and looked up: sha256 of the token.
func HashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// Register creates a user and a session. 400 on invalid input, 409 email_taken.
func (s *Service) Register(ctx context.Context, email, password, name string) (User, string, error) {
	email, password, name, err := NewRegistration(email, password, name)
	if err != nil {
		return User{}, "", err
	}
	hash := HashPassword(password)
	token := ids.Token()
	var u User
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		u, err = s.store.CreateUser(ctx, tx, User{ID: ids.New(ids.User), Email: email, Name: name}, hash)
		if errors.Is(err, errEmailTaken) {
			return apperr.New(apperr.EmailTaken, "email is already registered")
		}
		if err != nil {
			return err
		}
		return s.store.CreateSession(ctx, tx, HashToken(token), u.ID, clock.Now().Add(TokenTTL))
	})
	if err != nil {
		return User{}, "", err
	}
	return u, token, nil
}

// Login checks credentials under a per-email lock. More than MaxLoginFailures failures
// in LoginWindow, counting this attempt if it fails, gives 429 even with the right
// password (D5); unknown email and wrong password give the same 401 after the same work.
// The hash slot is taken before the transaction, so logins queued for a slot hold no
// database connection.
func (s *Service) Login(ctx context.Context, email, password string) (User, string, error) {
	email, err := LoginInput(email, password)
	if err != nil {
		return User{}, "", err
	}
	release := AcquireHashSlot()
	defer release()
	lower := strings.ToLower(email)
	var u User
	var token string
	failed, limited := false, false
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		u, token, failed, limited = User{}, "", false, false // InTx may run fn again: nothing from a failed run
		if err := s.store.LockLoginEmail(ctx, tx, lower); err != nil {
			return err
		}
		n, err := s.store.RecentFailures(ctx, tx, lower, clock.Now().Add(-LoginWindow))
		if err != nil {
			return err
		}
		if n > MaxLoginFailures {
			return ErrRateLimited()
		}
		found, hash, err := s.store.CredentialsByEmail(ctx, tx, email)
		known := err == nil
		if err != nil && !errors.Is(err, errNoRows) {
			return err
		}
		if !known {
			hash = s.dummyHash
		}
		if ok := VerifyPassword(password, hash); !ok || !known {
			failed, limited = true, n+1 > MaxLoginFailures
			return s.store.RecordFailure(ctx, tx, lower) // committed: the failure counts
		}
		u, token = found, ids.Token()
		return s.store.CreateSession(ctx, tx, HashToken(token), u.ID, clock.Now().Add(TokenTTL))
	})
	if err != nil {
		return User{}, "", err
	}
	if limited {
		return User{}, "", ErrRateLimited()
	}
	if failed {
		return User{}, "", ErrLoginFailed()
	}
	return u, token, nil
}

// Authenticate returns the user behind a live token, or 401.
func (s *Service) Authenticate(ctx context.Context, token string) (User, []byte, error) {
	th := HashToken(token)
	u, err := s.store.SessionUser(ctx, s.pool, th)
	if errors.Is(err, errNoRows) {
		return User{}, nil, apperr.UnauthenticatedErr()
	}
	return u, th, err
}

// Logout revokes the session behind tokenHash.
func (s *Service) Logout(ctx context.Context, tokenHash []byte) error {
	return s.store.RevokeSession(ctx, s.pool, tokenHash)
}

// UserByID returns a user or 404.
func (s *Service) UserByID(ctx context.Context, q db.Q, id string) (User, error) {
	u, err := s.store.UserByID(ctx, q, id)
	if errors.Is(err, errNoRows) {
		return u, apperr.NotFoundf("user")
	}
	return u, err
}

// UserByEmail returns a user by email (case-insensitive) or 404. For adding members.
func (s *Service) UserByEmail(ctx context.Context, q db.Q, email string) (User, error) {
	u, err := s.store.UserByEmail(ctx, q, strings.TrimSpace(email))
	if errors.Is(err, errNoRows) {
		return u, apperr.NotFoundf("user")
	}
	return u, err
}
