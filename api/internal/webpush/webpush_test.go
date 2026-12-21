package webpush

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// decrypt is an independent receiver-side implementation of RFC 8291 / RFC 8188.
func decrypt(t *testing.T, ua *ecdh.PrivateKey, authSecret, body []byte) []byte {
	t.Helper()
	if len(body) < 86 {
		t.Fatalf("body too short: %d", len(body))
	}
	salt := body[:16]
	rs := binary.BigEndian.Uint32(body[16:20])
	idlen := int(body[20])
	asPubBytes := body[21 : 21+idlen]
	ct := body[21+idlen:]
	if int(rs) < len(ct) {
		t.Fatalf("multiple records not supported by this test (rs=%d, ct=%d)", rs, len(ct))
	}
	asPub, err := ecdh.P256().NewPublicKey(asPubBytes)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := ua.ECDH(asPub)
	if err != nil {
		t.Fatal(err)
	}
	info := append(append([]byte("WebPush: info\x00"), ua.PublicKey().Bytes()...), asPubBytes...)
	ikm, _ := hkdf.Key(sha256.New, shared, authSecret, string(info), 32)
	cek, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		t.Fatalf("decrypt failed: %v", err)
	}
	// strip padding: trailing zeros then the 0x02 delimiter of the last record
	i := len(plain) - 1
	for i >= 0 && plain[i] == 0 {
		i--
	}
	if i < 0 || plain[i] != 2 {
		t.Fatalf("bad padding delimiter")
	}
	return plain[:i]
}

func newSub(t *testing.T) (Subscription, *ecdh.PrivateKey, []byte) {
	t.Helper()
	ua, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	return Subscription{Endpoint: "https://push.example/abc", P256dh: B64.EncodeToString(ua.PublicKey().Bytes()), Auth: B64.EncodeToString(auth)}, ua, auth
}

func mustB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := B64.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestRFC8291Vector checks the exact example from RFC 8291 section 5 / appendix A.
func TestRFC8291Vector(t *testing.T) {
	plaintext := mustB64(t, "V2hlbiBJIGdyb3cgdXAsIEkgd2FudCB0byBiZSBhIHdhdGVybWVsb24")
	asPriv, err := ecdh.P256().NewPrivateKey(mustB64(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	sub := Subscription{
		P256dh: "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4",
		Auth:   "BTBZMqHH6r4Tts7J_aSIgg",
	}
	salt := mustB64(t, "DGv6ra1nlYgDCS1FRnbzlw")
	got, err := encryptWith(sub, plaintext, asPriv, salt)
	if err != nil {
		t.Fatal(err)
	}
	want := "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if B64.EncodeToString(got) != want {
		t.Fatalf("RFC 8291 vector mismatch\n got  %s\n want %s", B64.EncodeToString(got), want)
	}
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	for _, msg := range []string{"", "x", `{"title":"อีก 30 นาทีเข้างาน","body":"กะวันนี้ 10:00–19:00 น.","tag":"start","url":"./"}`, strings.Repeat("ก", 1300)} {
		sub, ua, auth := newSub(t)
		body, err := Encrypt(sub, []byte(msg))
		if err != nil {
			t.Fatal(err)
		}
		if got := string(decrypt(t, ua, auth, body)); got != msg {
			t.Fatalf("round trip mismatch: %q != %q", got, msg)
		}
	}
}

func TestEncryptFreshKeysAndSalt(t *testing.T) {
	sub, _, _ := newSub(t)
	a, _ := Encrypt(sub, []byte("same"))
	b, _ := Encrypt(sub, []byte("same"))
	if string(a) == string(b) || string(a[:16]) == string(b[:16]) {
		t.Fatal("salt / ephemeral key must differ between messages")
	}
}

func TestEncryptRejects(t *testing.T) {
	sub, _, auth := newSub(t)
	if _, err := Encrypt(sub, make([]byte, maxPayload+1)); err == nil {
		t.Error("oversize payload accepted")
	}
	if _, err := Encrypt(sub, make([]byte, maxPayload)); err != nil {
		t.Errorf("max payload rejected: %v", err)
	}
	bad := sub
	bad.P256dh = "AAAA"
	if _, err := Encrypt(bad, []byte("x")); err == nil {
		t.Error("short p256dh accepted")
	}
	bad = sub
	bad.P256dh = B64.EncodeToString(append([]byte{4}, make([]byte, 64)...)) // not on curve
	if _, err := Encrypt(bad, []byte("x")); err == nil {
		t.Error("off-curve key accepted")
	}
	bad = sub
	bad.Auth = "AAAA"
	if _, err := Encrypt(bad, []byte("x")); err == nil {
		t.Error("short auth accepted")
	}
	// tampering with the ciphertext must fail authentication
	body, _ := Encrypt(sub, []byte("hello"))
	body[len(body)-1] ^= 1
	_, otherUA, _ := newSub(t)
	if _, err := tryDecrypt(otherUA, auth, body); err == nil {
		t.Error("wrong receiver key decrypted the message")
	}
}

// tryDecrypt reports failure instead of calling t.Fatal.
func tryDecrypt(ua *ecdh.PrivateKey, authSecret, body []byte) (out []byte, err error) {
	asPub, err := ecdh.P256().NewPublicKey(body[21:86])
	if err != nil {
		return nil, err
	}
	shared, err := ua.ECDH(asPub)
	if err != nil {
		return nil, err
	}
	info := append(append([]byte("WebPush: info\x00"), ua.PublicKey().Bytes()...), body[21:86]...)
	ikm, _ := hkdf.Key(sha256.New, shared, authSecret, string(info), 32)
	cek, _ := hkdf.Key(sha256.New, ikm, body[:16], "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, body[:16], "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	return gcm.Open(nil, nonce, body[86:], nil)
}

func TestVAPIDRoundTripAndSignature(t *testing.T) {
	pub, jwk, err := GenerateVAPID()
	if err != nil {
		t.Fatal(err)
	}
	jwkJSON, _ := json.Marshal(jwk)
	if len(mustB64(t, pub)) != 65 {
		t.Fatal("public key must be 65 bytes")
	}
	if len(mustB64(t, jwk.D)) != 32 || len(mustB64(t, jwk.X)) != 32 || len(mustB64(t, jwk.Y)) != 32 {
		t.Fatal("JWK members must be 32 bytes")
	}
	key, err := ParseVAPID(pub, jwkJSON)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	hdr, err := key.AuthHeader("https://fcm.googleapis.com/fcm/send/abc", "https://api.example.com", now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hdr, "vapid t=") || !strings.HasSuffix(hdr, ", k="+pub) {
		t.Fatalf("bad header %q", hdr)
	}
	jwt := strings.TrimSuffix(strings.TrimPrefix(hdr, "vapid t="), ", k="+pub)
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt parts: %d", len(parts))
	}
	var h map[string]string
	_ = json.Unmarshal(mustB64(t, parts[0]), &h)
	if h["alg"] != "ES256" || h["typ"] != "JWT" {
		t.Fatalf("bad jwt header %v", h)
	}
	var c struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}
	_ = json.Unmarshal(mustB64(t, parts[1]), &c)
	if c.Aud != "https://fcm.googleapis.com" || c.Sub != "https://api.example.com" || c.Exp != now.Add(time.Hour).Unix() {
		t.Fatalf("bad claims %+v", c)
	}
	// verify signature with the public key only
	raw := mustB64(t, pub)
	pk := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(raw[1:33]), Y: new(big.Int).SetBytes(raw[33:])}
	sig := mustB64(t, parts[2])
	if len(sig) != 64 {
		t.Fatalf("signature must be raw 64 bytes, got %d", len(sig))
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(pk, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("JWT signature does not verify")
	}
	digest[0] ^= 1
	if ecdsa.Verify(pk, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("signature verified for different data")
	}
	// aud keeps the port of the endpoint
	hdr, _ = key.AuthHeader("http://127.0.0.1:9999/x", "https://s", now)
	p := strings.Split(strings.TrimPrefix(strings.Split(hdr, ", k=")[0], "vapid t="), ".")
	_ = json.Unmarshal(mustB64(t, p[1]), &c)
	if c.Aud != "http://127.0.0.1:9999" {
		t.Fatalf("aud = %q", c.Aud)
	}
	if _, err := key.AuthHeader("not a url", "x", now); err == nil {
		t.Error("bad endpoint accepted")
	}
}

func TestParseVAPIDRejects(t *testing.T) {
	pub, jwk, _ := GenerateVAPID()
	pub2, _, _ := GenerateVAPID()
	good, _ := json.Marshal(jwk)
	if _, err := ParseVAPID(pub2, good); err == nil {
		t.Error("mismatched public key accepted")
	}
	if _, err := ParseVAPID(pub, []byte(`{"kty":"RSA"}`)); err == nil {
		t.Error("non-EC jwk accepted")
	}
	if _, err := ParseVAPID(pub, []byte(`nope`)); err == nil {
		t.Error("garbage jwk accepted")
	}
	// padded base64 (as WebCrypto/other tools sometimes emit) must still parse
	if _, err := ParseVAPID(pub+"=", good); err != nil {
		t.Errorf("padded public key rejected: %v", err)
	}
}

func TestSenderAgainstMockPushService(t *testing.T) {
	pub, jwk, _ := GenerateVAPID()
	jwkJSON, _ := json.Marshal(jwk)
	key, _ := ParseVAPID(pub, jwkJSON)
	sub, ua, auth := newSub(t)

	var got []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			if r.Header.Get("Content-Encoding") != "aes128gcm" || r.Header.Get("TTL") != "1800" ||
				r.Header.Get("Urgency") != "high" || r.Header.Get("Content-Type") != "application/octet-stream" {
				t.Errorf("bad headers: %v", r.Header)
			}
			if !strings.Contains(r.Header.Get("Authorization"), ", k="+pub) {
				t.Errorf("bad Authorization %q", r.Header.Get("Authorization"))
			}
			b := make([]byte, 5000)
			n, _ := r.Body.Read(b)
			got = b[:n]
			w.WriteHeader(201)
		case "/gone":
			w.WriteHeader(410)
			_, _ = w.Write([]byte("expired"))
		case "/redirect":
			http.Redirect(w, r, "/ok", http.StatusFound)
		}
	}))
	defer srv.Close()

	s := &Sender{Client: NewHTTPClient(true), Key: key, Subject: "https://api.example.com"}
	sub.Endpoint = srv.URL + "/ok"
	res, err := s.Send(context.Background(), sub, []byte(`{"title":"hi"}`), time.Now())
	if err != nil || !res.OK() || res.Status != 201 {
		t.Fatalf("send: %+v %v", res, err)
	}
	if string(decrypt(t, ua, auth, got)) != `{"title":"hi"}` {
		t.Fatal("mock service received wrong payload")
	}
	sub.Endpoint = srv.URL + "/gone"
	res, err = s.Send(context.Background(), sub, []byte("x"), time.Now())
	if err != nil || !res.Gone() || res.Body != "expired" {
		t.Fatalf("gone: %+v %v", res, err)
	}
	sub.Endpoint = srv.URL + "/redirect"
	res, _ = s.Send(context.Background(), sub, []byte("x"), time.Now())
	if res.Status != 302 {
		t.Fatalf("redirect must not be followed, got %d", res.Status)
	}
}

func TestSSRFGuard(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(201) }))
	defer srv.Close()
	pub, jwk, _ := GenerateVAPID()
	jwkJSON, _ := json.Marshal(jwk)
	key, _ := ParseVAPID(pub, jwkJSON)
	sub, _, _ := newSub(t)
	sub.Endpoint = srv.URL + "/x"
	s := &Sender{Client: NewHTTPClient(false), Key: key, Subject: "https://a"}
	_, err := s.Send(context.Background(), sub, []byte("x"), time.Now())
	if err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Fatalf("loopback endpoint must be refused, got %v", err)
	}
	if strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("error leaks the endpoint URL: %v", err)
	}
}

// TestNodeReferenceInterop encrypts with Go and decrypts with the independent reference
// implementation http_ece (Node), and verifies the VAPID JWT with node:crypto.
func TestNodeReferenceInterop(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script, _ := filepath.Abs("../../../test/ece_check.mjs")
	if _, err := os.Stat(filepath.Join(filepath.Dir(script), "node_modules", "http_ece")); err != nil {
		t.Skip("test/node_modules/http_ece not installed (cd test && npm install)")
	}
	type eceCase struct {
		UAPrivate string `json:"ua_private"`
		Auth      string `json:"auth"`
		Body      string `json:"body"`
		Plaintext string `json:"plaintext"`
	}
	type vapidCase struct {
		Header string `json:"header"`
		Public string `json:"public"`
		Aud    string `json:"aud"`
		Sub    string `json:"sub"`
	}
	var cases struct {
		ECE   []eceCase   `json:"ece"`
		VAPID []vapidCase `json:"vapid"`
	}
	for _, msg := range []string{`{"title":"อีก 30 นาทีเข้างาน","body":"กะวันนี้ 10:00–19:00 น. ที่ The Walk","tag":"start","url":"./"}`, "a", strings.Repeat("z", 3000)} {
		sub, ua, auth := newSub(t)
		body, err := Encrypt(sub, []byte(msg))
		if err != nil {
			t.Fatal(err)
		}
		cases.ECE = append(cases.ECE, eceCase{
			UAPrivate: B64.EncodeToString(ua.Bytes()), Auth: B64.EncodeToString(auth),
			Body: base64.StdEncoding.EncodeToString(body), Plaintext: msg,
		})
	}
	pub, jwk, _ := GenerateVAPID()
	jwkJSON, _ := json.Marshal(jwk)
	key, _ := ParseVAPID(pub, jwkJSON)
	hdr, _ := key.AuthHeader("https://updates.push.services.mozilla.com/wpush/v2/xyz", "https://yoguruto-api.onrender.com", time.Now())
	cases.VAPID = append(cases.VAPID, vapidCase{Header: hdr, Public: pub, Aud: "https://updates.push.services.mozilla.com", Sub: "https://yoguruto-api.onrender.com"})

	f := filepath.Join(t.TempDir(), "cases.json")
	b, _ := json.Marshal(cases)
	if err := os.WriteFile(f, b, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, script, f).CombinedOutput()
	if err != nil {
		t.Fatalf("node reference check failed: %v\n%s", err, out)
	}
	if !strings.HasPrefix(string(out), "OK 4") {
		t.Fatalf("unexpected output %q", out)
	}
}
