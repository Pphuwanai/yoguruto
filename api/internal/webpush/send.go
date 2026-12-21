package webpush

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"syscall"
	"time"
)

// NewHTTPClient returns the HTTP client used to talk to push services. Unless
// allowPrivate is set, it refuses to connect to loopback/private/link-local
// addresses so a forged subscription endpoint cannot be used for SSRF.
func NewHTTPClient(allowPrivate bool) *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second}
	if !allowPrivate {
		d.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(host)
			if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
				ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
				return errors.New("push endpoint resolves to a non-public address")
			}
			return nil
		}
	}
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DialContext:         d.DialContext,
			TLSHandshakeTimeout: 5 * time.Second,
			MaxIdleConnsPerHost: 2,
			IdleConnTimeout:     30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Sender sends encrypted, VAPID-signed pushes.
type Sender struct {
	Client  *http.Client
	Key     *VAPIDKey
	Subject string // JWT "sub": public API URL
	TTL     int    // seconds, default 1800
}

// Result is the push service's answer.
type Result struct {
	Status int
	Body   string // first bytes of the error body (empty on success)
}

// Gone reports whether the subscription no longer exists (404/410).
func (r Result) Gone() bool { return r.Status == http.StatusNotFound || r.Status == http.StatusGone }

// OK reports whether the push was accepted.
func (r Result) OK() bool { return r.Status >= 200 && r.Status < 300 }

// Send encrypts payload for sub and POSTs it to the subscription endpoint.
func (s *Sender) Send(ctx context.Context, sub Subscription, payload []byte, now time.Time) (Result, error) {
	body, err := Encrypt(sub, payload)
	if err != nil {
		return Result{}, err
	}
	auth, err := s.Key.AuthHeader(sub.Endpoint, s.Subject, now)
	if err != nil {
		return Result{}, err
	}
	ttl := s.TTL
	if ttl <= 0 {
		ttl = 1800
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.Itoa(ttl))
	req.Header.Set("Urgency", "high")
	req.Header.Set("Authorization", auth)
	resp, err := s.Client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // drop the URL: push endpoints are capability URLs and must not be logged
		}
		return Result{}, fmt.Errorf("push request failed: %w", err)
	}
	defer resp.Body.Close()
	res := Result{Status: resp.StatusCode}
	if !res.OK() {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		res.Body = string(b)
	} else {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	}
	return res, nil
}
