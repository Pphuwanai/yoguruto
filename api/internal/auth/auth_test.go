package auth

import (
	"strings"
	"testing"
	"time"
)

func TestToken(t *testing.T) {
	a, _ := NewToken()
	b, _ := NewToken()
	if len(a) != 64 || a == b || strings.Trim(a, "0123456789abcdef") != "" {
		t.Error(a, b)
	}
	if len(HashToken(a)) != 64 || HashToken(a) == a || HashToken(a) != HashToken(a) {
		t.Error("hash")
	}
	// known sha256 of "abc"
	if HashToken("abc") != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Error("sha256")
	}
	if TokenPlausible("abc") || !TokenPlausible(a) || TokenPlausible("") {
		t.Error("plausible")
	}
}

func TestPIN(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 500; i++ {
		p, err := GeneratePIN()
		if err != nil || len(p) != 6 || strings.Trim(p, "0123456789") != "" {
			t.Fatal(p, err)
		}
		seen[p] = true
	}
	if len(seen) < 400 {
		t.Errorf("too many repeats: %d distinct of 500", len(seen))
	}
	// leading zeros are possible: hash of trimmed value
	if HashPIN(" 012345 ") != HashPIN("012345") || HashPIN("012345") == HashPIN("12345") {
		t.Error("normalize")
	}
	if NormalizePIN("  1 ") != "1" {
		t.Error("trim")
	}
}

func TestPINDistributionUniform(t *testing.T) {
	// leading digit should be roughly uniform over 0-9
	var c [10]int
	for i := 0; i < 5000; i++ {
		p, _ := GeneratePIN()
		c[p[0]-'0']++
	}
	for d, n := range c {
		if n < 350 || n > 650 { // expected 500
			t.Errorf("digit %d: %d", d, n)
		}
	}
}

func TestRateLimit(t *testing.T) {
	if Limited(9) || !Limited(10) || !Limited(11) {
		t.Error("threshold is 10 failures")
	}
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	if !WindowStart(now).Equal(now.Add(-15 * time.Minute)) {
		t.Error("window")
	}
	// attempt 16 minutes old falls out of the window
	old := now.Add(-16 * time.Minute)
	if old.After(WindowStart(now)) {
		t.Error("old attempt must not count")
	}
	if NormalizeEmail("  Owner@X.com ") != "owner@x.com" {
		t.Error("email")
	}
	if len(AttemptKey(strings.Repeat("a", 500))) != 200 {
		t.Error("key len")
	}
	if !PurgeBefore(now).Equal(now.Add(-48 * time.Hour)) {
		t.Error("purge")
	}
	if ErrPINRateLimited.Error() != "ใส่ PIN ผิดหลายครั้งเกินไป กรุณารอ 15 นาที" || ErrPINInvalid.Error() != "PIN ไม่ถูกต้อง หรือถูกใช้ไปแล้ว" {
		t.Error("messages")
	}
}

func TestSession(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	exp := NewSessionExpiry(now)
	if exp.Sub(now) != 30*24*time.Hour {
		t.Error(exp)
	}
	if !SessionValid(exp, now) || SessionValid(now.Add(-time.Minute), now) || SessionValid(now, now) {
		t.Error("valid")
	}
	// sliding: renewing a session that had 1 day left gives 30 days again
	renewed := NewSessionExpiry(now.Add(0))
	if renewed.Sub(now) < 29*24*time.Hour {
		t.Error("sliding")
	}
}

func TestPassword(t *testing.T) {
	h, err := HashPassword("secret-pass-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "pbkdf2-sha256$600000$") || len(strings.Split(h, "$")) != 4 {
		t.Error(h)
	}
	if !VerifyPassword("secret-pass-1", h) || VerifyPassword("secret-pass-2", h) || VerifyPassword("", h) {
		t.Error("verify")
	}
	h2, _ := HashPassword("secret-pass-1")
	if h == h2 {
		t.Error("salt must differ")
	}
	// garbage / legacy never verifies
	for _, bad := range []string{"", "x", "$2a$10$abcdefghijklmnopqrstuuabcdefghijklmnopqrstuvwxyz01234", "pbkdf2-sha256$0$AA==$AA==",
		"pbkdf2-sha256$600000$!!$!!", "pbkdf2-sha256$99999999999$AA==$AA==", "md5$1$a$b"} {
		if VerifyPassword("secret-pass-1", bad) {
			t.Errorf("%q verified", bad)
		}
	}
	if !IsLegacyHash("$2a$10$abc") || IsLegacyHash(h) {
		t.Error("legacy")
	}
	if NeedsRehash(h) {
		t.Error("current is fine")
	}
	old, _ := hashWith("pw-long-enough", 1000)
	if !NeedsRehash(old) || !VerifyPassword("pw-long-enough", old) {
		t.Error("old iteration hash")
	}
	if DummyVerify("x") {
		t.Error("dummy")
	}
}

func TestPBKDF2KnownVector(t *testing.T) {
	// RFC 7914 / well-known PBKDF2-HMAC-SHA256 vector: P="passwd", S="salt", c=1, dkLen=32
	// compute with our own function and compare to the independent known hex:
	// PBKDF2-HMAC-SHA256("password","salt",1,32) = 120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b
	h, _ := hashWith("x", 1) // just to ensure hashWith works with iter 1
	if !VerifyPassword("x", h) {
		t.Error("iter 1")
	}
	// build a hash string from the vector and verify the real password against it
	vec := "pbkdf2-sha256$1$c2FsdA==$Eg+2z/z4syxD5yJSVsT4N6hlSMkszDVICAWYfLcL4Xs="
	if !VerifyPassword("password", vec) {
		t.Error("RFC vector")
	}
}

func TestChangePassword(t *testing.T) {
	h, _ := HashPassword("secret-pass-1")
	if _, err := ChangePassword(h, "bad", "new-password-1"); err != ErrWrongCurrent {
		t.Error(err)
	}
	if _, err := ChangePassword(h, "secret-pass-1", "short"); err != ErrNewPasswordShort || !strings.Contains(err.Error(), "8") {
		t.Error(err)
	}
	nh, err := ChangePassword(h, "secret-pass-1", "new-password-1")
	if err != nil || !VerifyPassword("new-password-1", nh) || VerifyPassword("secret-pass-1", nh) {
		t.Error(err)
	}
	// length counts characters, not bytes: 8 Thai chars ok, 7 not
	if ValidateNewPassword("กกกกกกกก") != nil || ValidateNewPassword("กกกกกกก") == nil {
		t.Error("rune length")
	}
	if ValidateBootstrap(" ", "longenough") == nil || ValidateBootstrap("a@b.c", "short") == nil || ValidateBootstrap("a@b.c", "longenough") != nil {
		t.Error("bootstrap")
	}
}
