package identity

import (
	"context"
	"errors"
	"time"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

var (
	errNoRows     = errors.New("not found")
	errEmailTaken = errors.New("email taken")
)

// Store is what the identity service needs from storage.
type Store interface {
	CreateUser(ctx context.Context, q db.Q, u User, passwordHash string) (User, error)  // errEmailTaken
	CredentialsByEmail(ctx context.Context, q db.Q, email string) (User, string, error) // errNoRows
	UserByID(ctx context.Context, q db.Q, id string) (User, error)                      // errNoRows
	UserByEmail(ctx context.Context, q db.Q, email string) (User, error)                // errNoRows
	CreateSession(ctx context.Context, q db.Q, tokenHash []byte, userID string, expiresAt time.Time) error
	SessionUser(ctx context.Context, q db.Q, tokenHash []byte) (User, error) // errNoRows unless live
	RevokeSession(ctx context.Context, q db.Q, tokenHash []byte) error
	LockLoginEmail(ctx context.Context, q db.Q, emailLower string) error
	RecentFailures(ctx context.Context, q db.Q, emailLower string, since time.Time) (int, error)
	RecordFailure(ctx context.Context, q db.Q, emailLower string) error
}
