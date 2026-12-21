// Package webpush implements Web Push message encryption (RFC 8291, aes128gcm
// content coding from RFC 8188) and VAPID authentication (RFC 8292, ES256).
package webpush

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
)

// Subscription is a browser push subscription as stored in push_subscriptions.
type Subscription struct {
	Endpoint string `json:"endpoint"`
	P256dh   string `json:"p256dh"` // user agent public key, base64url, 65-byte uncompressed point
	Auth     string `json:"auth"`   // 16-byte auth secret, base64url
}

const (
	recordSize = 4096
	// maxPayload is the largest plaintext that fits in a single record:
	// record size minus the 16-byte GCM tag and the 1-byte padding delimiter.
	maxPayload = recordSize - 16 - 1
)

// B64 is the unpadded base64url encoding used throughout Web Push.
var B64 = base64.RawURLEncoding

// decodeB64 accepts base64url with or without padding.
func decodeB64(s string) ([]byte, error) {
	for len(s) > 0 && s[len(s)-1] == '=' {
		s = s[:len(s)-1]
	}
	return B64.DecodeString(s)
}

// Encrypt encrypts payload for the subscription with a fresh ephemeral key and random salt.
func Encrypt(sub Subscription, payload []byte) ([]byte, error) {
	asKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return encryptWith(sub, payload, asKey, salt)
}

// encryptWith is Encrypt with explicit ephemeral key and salt (for tests).
func encryptWith(sub Subscription, payload []byte, asKey *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	if len(payload) > maxPayload {
		return nil, fmt.Errorf("payload too large (%d > %d bytes)", len(payload), maxPayload)
	}
	uaPub, err := decodeB64(sub.P256dh)
	if err != nil || len(uaPub) != 65 {
		return nil, errors.New("bad subscription p256dh key")
	}
	authSecret, err := decodeB64(sub.Auth)
	if err != nil || len(authSecret) < 16 {
		return nil, errors.New("bad subscription auth secret")
	}
	uaKey, err := ecdh.P256().NewPublicKey(uaPub)
	if err != nil {
		return nil, fmt.Errorf("bad subscription p256dh key: %w", err)
	}
	shared, err := asKey.ECDH(uaKey)
	if err != nil {
		return nil, err
	}
	asPub := asKey.PublicKey().Bytes() // 65 bytes

	// IKM = HKDF(auth, ecdh, "WebPush: info\0" || ua_public || as_public, 32)
	keyInfo := make([]byte, 0, 14+65+65)
	keyInfo = append(keyInfo, "WebPush: info\x00"...)
	keyInfo = append(keyInfo, uaPub...)
	keyInfo = append(keyInfo, asPub...)
	ikm, err := hkdf.Key(sha256.New, shared, authSecret, string(keyInfo), 32)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain := append(append(make([]byte, 0, len(payload)+1), payload...), 0x02) // 0x02 = last record
	sealed := gcm.Seal(nil, nonce, plain, nil)

	// Header: salt(16) || record size(4, BE) || idlen(1) || as_public(65), then ciphertext.
	out := make([]byte, 0, 16+4+1+len(asPub)+len(sealed))
	out = append(out, salt...)
	out = binary.BigEndian.AppendUint32(out, recordSize)
	out = append(out, byte(len(asPub)))
	out = append(out, asPub...)
	out = append(out, sealed...)
	return out, nil
}
