package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"yoguruto/api/internal/webpush"
)

// pushClient wraps the HTTP client used for push services.
type pushClient struct{ *http.Client }

func newPushClient(allowPrivate bool) pushClient {
	return pushClient{webpush.NewHTTPClient(allowPrivate)}
}

const (
	maxConcurrentPush = 8
	secretRefreshGap  = time.Minute
)

type pushMessage struct {
	OutboxID int64                  `json:"outbox_id"`
	Kind     string                 `json:"kind"`
	Title    string                 `json:"title"`
	Body     string                 `json:"body"`
	Subs     []webpush.Subscription `json:"subs"`
}

type pushBatch struct {
	VAPIDPublic     string          `json:"vapid_public"`
	VAPIDPrivateJWK json.RawMessage `json:"vapid_private_jwk"`
	Messages        []pushMessage   `json:"messages"`
}

// pushPayload is what the service worker receives.
type pushPayload struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Tag   string `json:"tag"`
	URL   string `json:"url"`
}

type pushResult struct {
	OutboxID      int64    `json:"outbox_id"`
	Result        string   `json:"result"`
	GoneEndpoints []string `json:"gone_endpoints"`
}

func (s *Server) checkCronSecret(ctx context.Context, got string) bool {
	if got == "" {
		return false
	}
	s.secretMu.Lock()
	secret, checked := s.cronSecret, s.secretChecked
	s.secretMu.Unlock()
	if constantTimeEqual(got, secret) {
		return true
	}
	// The secret may have been rotated in the database: re-read it, at most once a minute.
	if time.Since(checked) > secretRefreshGap {
		if err := s.refreshCronSecret(ctx); err == nil {
			s.secretMu.Lock()
			secret = s.cronSecret
			s.secretMu.Unlock()
			return constantTimeEqual(got, secret)
		}
	}
	return false
}

// tick is called every minute by pg_cron (via pg_net). It keeps the free server awake and
// sends the Web Push messages that cron_tick() queued in notify_outbox.
func (s *Server) tick(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	if !s.checkCronSecret(ctx, r.Header.Get("X-Cron-Secret")) {
		writeJSON(w, http.StatusUnauthorized, unauthorized)
		return
	}
	raw, err := s.queryJSON(ctx, `select push_claim_batch()`)
	if err != nil {
		s.fail(w, r, err, false)
		return
	}
	var batch pushBatch
	if err := json.Unmarshal(raw, &batch); err != nil {
		s.fail(w, r, err, false)
		return
	}
	if len(batch.Messages) == 0 { // the common case: nothing to do, answer fast
		writeJSON(w, 200, map[string]any{"ok": true, "sent": 0, "failed": 0, "messages": 0})
		return
	}

	results, sent, failed := s.sendBatch(ctx, &batch)
	summary := fmt.Sprintf("ส่งสำเร็จ %d ไม่สำเร็จ %d", sent, failed)
	rep, _ := json.Marshal(results)
	// Report with a fresh context: the claimed messages must be recorded even if ctx is nearly spent.
	rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer rcancel()
	if err := s.exec(rctx, `select push_report($1::jsonb, $2)`, string(rep), summary); err != nil {
		s.fail(w, r, err, false)
		return
	}
	s.log.Info("push batch", "messages", len(batch.Messages), "sent", sent, "failed", failed)
	writeJSON(w, 200, map[string]any{"ok": true, "sent": sent, "failed": failed, "messages": len(batch.Messages)})
}

// sendBatch delivers every message to every subscription (bounded concurrency).
func (s *Server) sendBatch(ctx context.Context, batch *pushBatch) (results []pushResult, sent, failed int) {
	var key *webpush.VAPIDKey
	if batch.VAPIDPublic != "" && len(batch.VAPIDPrivateJWK) > 0 && string(batch.VAPIDPrivateJWK) != "null" {
		k, err := webpush.ParseVAPID(batch.VAPIDPublic, batch.VAPIDPrivateJWK)
		if err != nil {
			s.log.Error("invalid VAPID keys", "err", err.Error())
		} else {
			key = k
		}
	}
	subject := s.publicURL
	if subject == "" {
		subject = "https://localhost" // JWT "sub" must be an https: or mailto: URL
	}
	var sender *webpush.Sender
	if key != nil {
		sender = &webpush.Sender{Client: s.pushHTTP.Client, Key: key, Subject: subject, TTL: 1800}
	}

	results = make([]pushResult, len(batch.Messages))
	statuses := make([][]string, len(batch.Messages))
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		sem = make(chan struct{}, maxConcurrentPush)
	)
	for i, m := range batch.Messages {
		results[i] = pushResult{OutboxID: m.OutboxID, GoneEndpoints: []string{}}
		switch {
		case sender == nil:
			results[i].Result = "no_vapid_keys"
			failed++
			continue
		case len(m.Subs) == 0:
			results[i].Result = "no_subscription"
			continue
		}
		statuses[i] = make([]string, len(m.Subs))
		payload, _ := json.Marshal(pushPayload{Title: m.Title, Body: m.Body, Tag: m.Kind, URL: "./"})
		for j, sub := range m.Subs {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				res, err := sender.Send(ctx, sub, payload, time.Now())
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err != nil:
					statuses[i][j] = "error " + err.Error()
					failed++
				case res.OK():
					statuses[i][j] = fmt.Sprint(res.Status)
					sent++
				default:
					statuses[i][j] = fmt.Sprint(res.Status)
					if res.Body != "" {
						statuses[i][j] += " " + res.Body
					}
					if res.Gone() {
						results[i].GoneEndpoints = append(results[i].GoneEndpoints, sub.Endpoint)
					}
					failed++
				}
			}()
		}
	}
	wg.Wait()
	for i := range results {
		if statuses[i] != nil {
			results[i].Result = joinStatuses(statuses[i])
		}
	}
	return results, sent, failed
}

func joinStatuses(s []string) string {
	out := ""
	for i, v := range s {
		if i > 0 {
			out += "; "
		}
		out += v
	}
	return out
}
