// Package auth holds the pure security primitives: one-time 6-digit staff PINs,
// device / session tokens (random, stored only as sha256 hex), owner password
// hashing (PBKDF2-SHA256 from the standard library), rate-limit policy and the
// sliding 30-day owner session. No database access.
//
// Password format (self-describing, upgradeable):
//
//	pbkdf2-sha256$<iterations>$<salt base64 std>$<hash base64 std>
//
// Legacy bcrypt hashes ("$2...") from the old pgcrypto implementation cannot
// be verified without a bcrypt library; IsLegacyHash lets callers detect them
// (the owner must be re-created / reset).
package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Policy constants.
const (
	PBKDF2Iterations = 600000 // OWASP 2023 for PBKDF2-HMAC-SHA256
	maxIterations    = 10_000_000
	saltLen          = 16
	keyLen           = 32
	MinPasswordLen   = 8
	TokenBytes       = 32
	MinTokenLen      = 32 // shorter tokens are rejected without a lookup
	PINDigits        = 6
	PINMaxTries      = 20

	MaxFailures   = 10
	FailureWindow = 15 * time.Minute
	SessionTTL    = 30 * 24 * time.Hour
	AttemptKeyMax = 200
	AttemptKeep   = 48 * time.Hour // how long auth_attempts rows are kept
)

// Messages (Thai, identical to the former SQL).
var (
	ErrPINRateLimited   = errors.New("ใส่ PIN ผิดหลายครั้งเกินไป กรุณารอ 15 นาที")
	ErrPINInvalid       = errors.New("PIN ไม่ถูกต้อง หรือถูกใช้ไปแล้ว")
	ErrPINGenerate      = errors.New("สร้าง PIN ไม่สำเร็จ ลองใหม่")
	ErrWrongCurrent     = errors.New("รหัสผ่านปัจจุบันไม่ถูกต้อง")
	ErrNewPasswordShort = errors.New("รหัสผ่านใหม่ต้องยาวอย่างน้อย 8 ตัวอักษร")
	ErrOwnerNotFound    = errors.New("ไม่พบบัญชี")
)

// Owner login error codes (API codes, not Thai).
const (
	CodeInvalid     = "invalid"
	CodeRateLimited = "rate_limited"
)

// ---- tokens ------------------------------------------------------------

// NewToken returns 32 random bytes as 64 hex chars.
func NewToken() (string, error) {
	b := make([]byte, TokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// HashToken is the sha256 hex stored in the database instead of the token.
func HashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// TokenPlausible is false for nil/short tokens that can be rejected without a lookup.
func TokenPlausible(token string) bool { return len(token) >= MinTokenLen }

// ---- staff PIN ---------------------------------------------------------

// GeneratePIN returns a uniformly random 6-digit PIN (leading zeros kept).
func GeneratePIN() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// NormalizePIN trims surrounding spaces like trim() in SQL.
func NormalizePIN(pin string) string { return strings.Trim(pin, " ") }

// HashPIN is sha256 hex of the normalized PIN (PINs are one-time and short-lived;
// the unique index on the hash lets the owner flow detect collisions).
func HashPIN(pin string) string { return HashToken(NormalizePIN(pin)) }

// ---- rate limiting -----------------------------------------------------

// Rate-limit kinds stored in auth_attempts.kind.
const (
	KindPIN   = "pin"   // global: key ""
	KindOwner = "owner" // per normalized email
)

// WindowStart is the earliest attempt time that still counts.
func WindowStart(now time.Time) time.Time { return now.Add(-FailureWindow) }

// Limited reports whether recent failures block further attempts.
// PIN: count all failures in the window (global). Owner: failures for that email.
func Limited(recentFailures int) bool { return recentFailures >= MaxFailures }

// NormalizeEmail is lower(trim(email)).
func NormalizeEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// AttemptKey is the key stored for an owner attempt: the email cut to 200 chars.
func AttemptKey(email string) string {
	e := NormalizeEmail(email)
	if utf8.RuneCountInString(e) > AttemptKeyMax {
		e = string([]rune(e)[:AttemptKeyMax])
	}
	return e
}

// PurgeBefore is the cut-off for deleting old attempt rows.
func PurgeBefore(now time.Time) time.Time { return now.Add(-AttemptKeep) }

// ---- owner sessions (30 days, sliding) ----------------------------------

// NewSessionExpiry is the expiry for a fresh or renewed session.
func NewSessionExpiry(now time.Time) time.Time { return now.Add(SessionTTL) }

// SessionValid reports whether a session expiring at expiresAt is still usable.
func SessionValid(expiresAt, now time.Time) bool { return expiresAt.After(now) }

// ---- passwords (PBKDF2-SHA256) ------------------------------------------

const prefix = "pbkdf2-sha256"

// ValidateNewPassword enforces the minimum length (counted in characters).
func ValidateNewPassword(pw string) error {
	if utf8.RuneCountInString(pw) < MinPasswordLen {
		return ErrNewPasswordShort
	}
	return nil
}

// HashPassword hashes pw with a random salt and the current iteration count.
func HashPassword(pw string) (string, error) { return hashWith(pw, PBKDF2Iterations) }

func hashWith(pw string, iter int) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, pw, salt, iter, keyLen)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s$%d$%s$%s", prefix, iter,
		base64.StdEncoding.EncodeToString(salt), base64.StdEncoding.EncodeToString(key)), nil
}

func parse(enc string) (iter int, salt, key []byte, ok bool) {
	p := strings.Split(enc, "$")
	if len(p) != 4 || p[0] != prefix {
		return
	}
	n, err := strconv.Atoi(p[1])
	if err != nil || n < 1 || n > maxIterations {
		return
	}
	s, err1 := base64.StdEncoding.DecodeString(p[2])
	k, err2 := base64.StdEncoding.DecodeString(p[3])
	if err1 != nil || err2 != nil || len(s) == 0 || len(k) == 0 {
		return
	}
	return n, s, k, true
}

// VerifyPassword checks pw against an encoded hash in constant time.
// Malformed or legacy hashes never verify.
func VerifyPassword(pw, enc string) bool {
	iter, salt, want, ok := parse(enc)
	if !ok {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iter, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// NeedsRehash is true when the hash uses fewer iterations than the current policy.
func NeedsRehash(enc string) bool {
	iter, _, _, ok := parse(enc)
	return ok && iter < PBKDF2Iterations
}

// IsLegacyHash reports an old pgcrypto bcrypt hash ($2a$/$2b$/$2y$) that this
// package cannot verify.
func IsLegacyHash(enc string) bool { return strings.HasPrefix(enc, "$2") }

var dummyHash string

// DummyVerify burns the same CPU as a real verification so that "unknown
// email" and "wrong password" take similar time. Always returns false.
func DummyVerify(pw string) bool {
	if dummyHash == "" {
		dummyHash, _ = hashWith("dummy", PBKDF2Iterations)
	}
	VerifyPassword(pw, dummyHash)
	return false
}

// ChangePassword validates a password change: current must verify, new must be
// long enough (checked in that order, like the SQL function).
func ChangePassword(currentHash, current, newPw string) (newHash string, err error) {
	if !VerifyPassword(current, currentHash) {
		return "", ErrWrongCurrent
	}
	if err := ValidateNewPassword(newPw); err != nil {
		return "", err
	}
	return HashPassword(newPw)
}

// ValidateBootstrap checks the first-owner inputs (non-empty email, password >= 8).
func ValidateBootstrap(email, password string) error {
	if NormalizeEmail(email) == "" || ValidateNewPassword(password) != nil {
		return errors.New("invalid email or password")
	}
	return nil
}
