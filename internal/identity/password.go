package identity

import (
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"runtime"
	"strings"

	"golang.org/x/crypto/argon2"

	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

// argon2id parameters (OWASP minimum: 19 MiB, 2 passes, 1 lane).
const (
	argonTime    = 2
	argonMemory  = 19 * 1024
	argonThreads = 1
	argonKeyLen  = 32
	argonSaltLen = 16
)

// hashSlots bounds how many hashes run at once, so a burst of logins can't use
// unbounded memory (each hash takes 19 MiB).
var hashSlots = make(chan struct{}, 2*runtime.GOMAXPROCS(0))

// AcquireHashSlot blocks until a hash slot is free and returns the func that frees it.
// Take it before opening a transaction: waiting for a slot must never hold a pool
// connection, or a login flood parks every connection here and stalls every route.
func AcquireHashSlot() (release func()) {
	hashSlots <- struct{}{}
	return func() { <-hashSlots }
}

// HashPassword returns an encoded argon2id hash with a random salt. It takes its own
// hash slot, so don't call it while holding one or inside a transaction.
func HashPassword(password string) string {
	salt := ids.Secret(argonSaltLen)
	release := AcquireHashSlot()
	defer release()
	key := derive(password, salt, argonTime, argonMemory, argonThreads)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))
}

// VerifyPassword reports whether password matches encoded, in constant time.
// The caller must hold a slot from AcquireHashSlot (taken before any transaction).
func VerifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var m uint32
	var t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil {
		return false
	}
	got := derive(password, salt, t, m, p)
	return subtle.ConstantTimeCompare(got, want) == 1
}

// derive runs argon2id. It takes no slot itself: its callers hold one.
func derive(password string, salt []byte, t, m uint32, p uint8) []byte {
	return argon2.IDKey([]byte(password), salt, t, m, p, argonKeyLen)
}
