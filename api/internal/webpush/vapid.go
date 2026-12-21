package webpush

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"time"
)

// JWK is the private VAPID key as stored in app_secrets.vapid_private_jwk.
type JWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
	D   string `json:"d"`
}

// VAPIDKey is a parsed VAPID key pair.
type VAPIDKey struct {
	Public string // base64url of the 65-byte uncompressed public key (the "k=" value)
	priv   *ecdsa.PrivateKey
}

// GenerateVAPID creates a new P-256 key pair and returns the public key (base64url) and private JWK.
func GenerateVAPID() (string, JWK, error) {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return "", JWK{}, err
	}
	pub := k.PublicKey().Bytes() // 0x04 || X || Y
	jwk := JWK{
		Kty: "EC", Crv: "P-256",
		X: B64.EncodeToString(pub[1:33]),
		Y: B64.EncodeToString(pub[33:65]),
		D: B64.EncodeToString(k.Bytes()),
	}
	return B64.EncodeToString(pub), jwk, nil
}

// ParseVAPID builds a VAPIDKey from the stored public key and private JWK (JSON).
func ParseVAPID(public string, jwkJSON []byte) (*VAPIDKey, error) {
	var j JWK
	if err := json.Unmarshal(jwkJSON, &j); err != nil {
		return nil, fmt.Errorf("bad vapid jwk: %w", err)
	}
	if j.Kty != "EC" || j.Crv != "P-256" {
		return nil, errors.New("vapid jwk must be EC P-256")
	}
	x, err1 := decodeB64(j.X)
	y, err2 := decodeB64(j.Y)
	d, err3 := decodeB64(j.D)
	if err1 != nil || err2 != nil || err3 != nil || len(d) == 0 {
		return nil, errors.New("bad vapid jwk coordinates")
	}
	priv := &ecdsa.PrivateKey{D: new(big.Int).SetBytes(d)}
	priv.Curve = elliptic.P256()
	priv.X = new(big.Int).SetBytes(x)
	priv.Y = new(big.Int).SetBytes(y)
	if !priv.Curve.IsOnCurve(priv.X, priv.Y) {
		return nil, errors.New("vapid public key is not on the curve")
	}
	// The published public key must match the private key.
	want := make([]byte, 65)
	want[0] = 4
	priv.X.FillBytes(want[1:33])
	priv.Y.FillBytes(want[33:65])
	if pub, err := decodeB64(public); err != nil || string(pub) != string(want) {
		return nil, errors.New("vapid public key does not match private key")
	}
	return &VAPIDKey{Public: B64.EncodeToString(want), priv: priv}, nil
}

// AuthHeader returns the Authorization header value ("vapid t=<jwt>, k=<public>")
// for a push to endpoint. subject is the JWT "sub" claim (https: or mailto: URL).
func (k *VAPIDKey) AuthHeader(endpoint, subject string, now time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", errors.New("bad push endpoint")
	}
	header, _ := json.Marshal(map[string]string{"typ": "JWT", "alg": "ES256"})
	claims, _ := json.Marshal(map[string]any{
		"aud": u.Scheme + "://" + u.Host,
		"exp": now.Add(time.Hour).Unix(),
		"sub": subject,
	})
	unsigned := B64.EncodeToString(header) + "." + B64.EncodeToString(claims)
	digest := sha256.Sum256([]byte(unsigned))
	r, s, err := ecdsa.Sign(rand.Reader, k.priv, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64) // JWS ES256 = raw r||s, 32 bytes each
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return "vapid t=" + unsigned + "." + B64.EncodeToString(sig) + ", k=" + k.Public, nil
}
