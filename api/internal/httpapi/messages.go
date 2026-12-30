package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"yoguruto/api/internal/notify"
	"yoguruto/api/internal/store"
)

// Messages from employees to the owner (migrations/002_messages.sql).

const (
	msgMaxRunes  = 2000
	msgPerDay    = 10 // per device, named and anonymous together
	msgListLimit = 200
	replyTitle   = "เจ้าของร้านตอบข้อความของคุณ"
)

// msgLimiter counts recent messages per device in memory only, so anonymous messages leave no trace of the
// sender in the database. A restart resets it, which is acceptable for an anti-spam limit.
type msgLimiter struct {
	mu   sync.Mutex
	sent map[int][]time.Time
}

func (l *msgLimiter) allow(deviceID int, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sent == nil {
		l.sent = map[int][]time.Time{}
	}
	cut := now.Add(-24 * time.Hour)
	keep := l.sent[deviceID][:0]
	for _, t := range l.sent[deviceID] {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	if len(keep) >= msgPerDay {
		l.sent[deviceID] = keep
		return false
	}
	l.sent[deviceID] = append(keep, now)
	return true
}

func cleanText(s string) (string, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	return s, s != "" && utf8.RuneCountInString(s) <= msgMaxRunes
}

// ---------------------------------------------------------------- employee

type jEmpMessage struct {
	ID        int64   `json:"id"`
	Body      string  `json:"body"`
	CreatedAt *tstamp `json:"created_at"`
	Reply     *string `json:"reply"`
	RepliedAt *tstamp `json:"replied_at"`
	NewReply  bool    `json:"new_reply"`
}

// GET /api/employee/messages: own named messages (anonymous ones are not linked to anyone); marks replies seen.
func (s *Server) empMessages(ctx context.Context, _ *http.Request, token string) (any, error) {
	dev, err := s.device(ctx, token)
	if err != nil {
		return nil, err
	}
	l, err := s.st.ListEmployeeMessages(ctx, dev.EmployeeID, msgListLimit)
	if err != nil {
		return nil, err
	}
	out := make([]jEmpMessage, 0, len(l))
	for _, m := range l {
		fresh := m.RepliedAt != nil && (m.ReplySeenAt == nil || m.ReplySeenAt.Before(*m.RepliedAt))
		out = append(out, jEmpMessage{m.ID, m.Body, ts(m.CreatedAt), m.Reply, tsp(m.RepliedAt), fresh})
	}
	if err := s.st.MarkRepliesSeen(ctx, dev.EmployeeID, time.Now()); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "messages": out}, nil
}

// POST /api/employee/messages {body, anonymous}
func (s *Server) empSendMessage(ctx context.Context, r *http.Request, token string) (any, error) {
	var b struct {
		Body      string `json:"body"`
		Anonymous bool   `json:"anonymous"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	body, ok := cleanText(b.Body)
	if !ok {
		return nil, &empError{msg: "กรุณาพิมพ์ข้อความ (ไม่เกิน 2,000 ตัวอักษร)"}
	}
	dev, err := s.device(ctx, token)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if !s.msgLimit.allow(dev.DeviceID, now) {
		return nil, &empError{msg: "ส่งข้อความวันนี้ครบ 10 ข้อความแล้ว ลองใหม่พรุ่งนี้"}
	}
	if _, err := s.st.CreateMessage(ctx, dev.EmployeeID, body, b.Anonymous, now); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "anonymous": b.Anonymous}, nil
}

// ---------------------------------------------------------------- owner

type jMessage struct {
	ID         int64   `json:"id"`
	EmployeeID *int    `json:"employee_id"`
	Name       *string `json:"name"`
	Nickname   *string `json:"nickname"`
	Anonymous  bool    `json:"anonymous"`
	Body       string  `json:"body"`
	CreatedAt  *tstamp `json:"created_at"`
	DateOnly   bool    `json:"date_only"` // anonymous: only the day is known
	ReadAt     *tstamp `json:"read_at"`
	Reply      *string `json:"reply"`
	RepliedAt  *tstamp `json:"replied_at"`
	CanReply   bool    `json:"can_reply"`
}

func (s *Server) adminMessages(ctx context.Context, _ *http.Request, _ *owner) (any, error) {
	l, err := s.st.ListMessages(ctx, msgListLimit)
	if err != nil {
		return nil, err
	}
	out := make([]jMessage, 0, len(l))
	for _, m := range l {
		out = append(out, jMessage{ID: m.ID, EmployeeID: m.EmployeeID, Name: m.Name, Nickname: m.Nickname, Anonymous: m.Anonymous,
			Body: m.Body, CreatedAt: ts(m.CreatedAt), DateOnly: m.Anonymous, ReadAt: tsp(m.ReadAt), Reply: m.Reply,
			RepliedAt: tsp(m.RepliedAt), CanReply: !m.Anonymous && m.EmployeeID != nil})
	}
	return out, nil
}

func (s *Server) adminReadMessage(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	id, err := pathInt(r, "id")
	if err != nil {
		return nil, err
	}
	if err := s.st.MarkMessageRead(ctx, int64(id), time.Now()); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, bad("ไม่พบข้อความ")
		}
		return nil, err
	}
	return okObj, nil
}

func (s *Server) adminReplyMessage(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	id, err := pathInt(r, "id")
	if err != nil {
		return nil, err
	}
	var b struct {
		Reply string `json:"reply"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	reply, ok := cleanText(b.Reply)
	if !ok {
		return nil, bad("กรุณาพิมพ์คำตอบ (ไม่เกิน 2,000 ตัวอักษร)")
	}
	push := store.Notification{Kind: notify.KindMessage, Title: replyTitle, Body: preview(reply, 120)}
	switch err := s.st.ReplyMessage(ctx, int64(id), reply, push, time.Now()); {
	case err == nil:
		return okObj, nil
	case errors.Is(err, store.ErrNotFound):
		return nil, bad("ไม่พบข้อความ")
	case errors.Is(err, store.ErrInvalid):
		return nil, bad("ตอบกลับข้อความที่ไม่ระบุชื่อไม่ได้")
	default:
		return nil, err
	}
}

// preview cuts s to n runes on one line.
func preview(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}
