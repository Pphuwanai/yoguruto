package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"yoguruto/api/internal/auth"
	"yoguruto/api/internal/notify"
	"yoguruto/api/internal/payroll"
	"yoguruto/api/internal/schedule"
	"yoguruto/api/internal/store"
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

// tick is called every minute by pg_cron (via pg_net). It keeps the free server awake, queues the due
// start/end reminders (unique key employee+date+kind prevents duplicates) and sends the queued Web Push messages.
func (s *Server) tick(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	if !s.checkCronSecret(ctx, r.Header.Get("X-Cron-Secret")) {
		writeJSON(w, http.StatusUnauthorized, unauthorized)
		return
	}
	now := time.Now()
	if err := s.queueReminders(ctx, now); err != nil {
		s.fail(w, r, err, false)
		return
	}
	if err := s.st.RecordTick(ctx, now); err != nil {
		s.fail(w, r, err, false)
		return
	}
	s.maybePrune(ctx, now)

	out, err := s.st.ClaimNotifications(ctx, now, now.Add(-notify.ClaimFreshness), 200)
	if err != nil {
		s.fail(w, r, err, false)
		return
	}
	if len(out) == 0 { // the common case: nothing to do, answer fast
		writeJSON(w, 200, map[string]any{"ok": true, "sent": 0, "failed": 0, "messages": 0})
		return
	}
	as, err := s.st.GetAppState(ctx)
	if err != nil {
		s.fail(w, r, err, false)
		return
	}
	batch := pushBatch{VAPIDPublic: deref(as.VAPIDPublic), VAPIDPrivateJWK: as.VAPIDPrivateJWK}
	for _, o := range out {
		subs := make([]webpush.Subscription, 0, len(o.Subs))
		for _, x := range o.Subs {
			subs = append(subs, webpush.Subscription{Endpoint: x.Endpoint, P256dh: x.P256dh, Auth: x.Auth})
		}
		batch.Messages = append(batch.Messages, pushMessage{OutboxID: o.ID, Kind: o.Kind, Title: o.Title, Body: o.Body, Subs: subs})
	}

	results, sent, failed := s.sendBatch(ctx, &batch)
	summary := fmt.Sprintf("ส่งสำเร็จ %d ไม่สำเร็จ %d", sent, failed)
	// Report with a fresh context: the claimed messages must be recorded even if ctx is nearly spent.
	rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer rcancel()
	var gone []string
	for _, res := range results {
		if err := s.st.ReportNotification(rctx, res.OutboxID, res.Result); err != nil {
			s.fail(w, r, err, false)
			return
		}
		gone = append(gone, res.GoneEndpoints...)
	}
	if err := s.st.DeleteSubscriptions(rctx, gone); err != nil {
		s.fail(w, r, err, false)
		return
	}
	if err := s.st.RecordPush(rctx, time.Now(), summary); err != nil {
		s.fail(w, r, err, false)
		return
	}
	s.log.Info("push batch", "messages", len(batch.Messages), "sent", sent, "failed", failed)
	writeJSON(w, 200, map[string]any{"ok": true, "sent": sent, "failed": failed, "messages": len(batch.Messages)})
}

// queueReminders inserts the start / end reminders that are due now.
func (s *Server) queueReminders(ctx context.Context, now time.Time) error {
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return err
	}
	today := schedule.Today(now)
	recs, err := s.st.ListDayRecords(ctx, schedule.FormatDate(schedule.AddDays(today, -1)), schedule.FormatDate(schedule.AddDays(today, 1)), nil)
	if err != nil {
		return err
	}
	ps := pSettings(st)
	var shifts []notify.ShiftInfo
	var atts []notify.AttInfo
	for _, rec := range recs {
		date := mustDate(rec.WorkDate)
		if rec.Shift != nil {
			shifts = append(shifts, notify.ShiftInfo{EmployeeID: rec.Employee.ID, Active: rec.Employee.Active, WorkDate: date,
				Start: mustClock(rec.Shift.StartTime), End: mustClock(rec.Shift.EndTime), BranchName: deref(rec.Shift.BranchName),
				CheckedIn: rec.Att != nil})
		}
		if rec.Att != nil {
			atts = append(atts, notify.AttInfo{EmployeeID: rec.Employee.ID, Active: rec.Employee.Active, WorkDate: date,
				Status: rec.Att.Status, EndTS: payroll.ExpectedEnd(rec.Att.CheckInAt, date, pShift(rec.Shift), ps)})
		}
	}
	for _, rem := range notify.Due(now, st.NotifyBeforeMinutes, shifts, atts, nil) {
		d := rem.WorkDate
		if _, err := s.st.InsertNotification(ctx, store.Notification{EmployeeID: rem.EmployeeID, WorkDate: &d, Kind: rem.Kind,
			Title: rem.Title, Body: rem.Body}); err != nil {
			return err
		}
	}
	return nil
}

// maybePrune removes old housekeeping rows at most once an hour.
func (s *Server) maybePrune(ctx context.Context, now time.Time) {
	s.pruneMu.Lock()
	if now.Sub(s.lastPrune) < time.Hour {
		s.pruneMu.Unlock()
		return
	}
	s.lastPrune = now
	s.pruneMu.Unlock()
	if err := s.st.Prune(ctx, now, auth.PurgeBefore(now), notify.RetentionBefore(now)); err != nil {
		s.log.Error("prune failed", "err", err.Error())
	}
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
		// Reminders share a tag per kind so a newer one replaces the older on the phone;
		// decisions and replies are each their own news, so each gets its own tag.
		tag := m.Kind
		if m.Kind == notify.KindDecision || m.Kind == notify.KindMessage {
			tag = fmt.Sprintf("%s-%d", m.Kind, m.OutboxID)
		}
		payload, _ := json.Marshal(pushPayload{Title: m.Title, Body: m.Body, Tag: tag, URL: "./"})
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
