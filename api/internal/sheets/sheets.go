// Package sheets appends attendance events to a Google Sheet through a Google Apps Script web app
// (docs/sheets/apps-script.gs). The API POSTs one JSON row per event; the script appends it.
//
// Delivery is best effort: Send returns at once and posts in the background with a few retries. A failure is
// logged and never affects the request that produced the event. The database stays the source of truth.
package sheets

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// Row is one line in the sheet. Field order here is the column order the script writes.
type Row struct {
	At         string `json:"at"`          // event time, Bangkok "2006-01-02 15:04:05"
	Event      string `json:"event"`       // check_in | approve | approve_request
	EventLabel string `json:"event_label"` // Thai label for people reading the sheet
	WorkDate   string `json:"work_date"`   // YYYY-MM-DD
	EmployeeID int    `json:"employee_id"`
	Name       string `json:"name"`
	Nickname   string `json:"nickname"`
	Branch     string `json:"branch"`
	CheckIn    string `json:"check_in"`    // HH:MM, Bangkok
	ShiftStart string `json:"shift_start"` // HH:MM ("" = no shift)
	ShiftEnd   string `json:"shift_end"`
	Status     string `json:"status"`     // Thai label: ผ่าน | รออนุมัติ | ไม่อนุมัติ
	DistanceM  string `json:"distance_m"` // metres from the branch for GPS check-ins
	Source     string `json:"source"`     // gps | request | admin
	Note       string `json:"note"`
}

// Client posts rows to the web app. A nil *Client is valid and does nothing (feature off).
type Client struct {
	url, secret string
	http        *http.Client
	log         *slog.Logger
	retryDelay  time.Duration
	wg          sync.WaitGroup
}

// New returns nil when url is empty, which disables the feature.
func New(url, secret string, log *slog.Logger) *Client {
	if url == "" {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	return &Client{url: url, secret: secret, log: log, retryDelay: 2 * time.Second,
		// Apps Script answers a POST with a 302 to script.googleusercontent.com; the default client follows it.
		http: &http.Client{Timeout: 20 * time.Second}}
}

// Enabled reports whether rows are sent.
func (c *Client) Enabled() bool { return c != nil }

// Send queues the row for delivery in the background and returns immediately.
func (c *Client) Send(row Row) {
	if c == nil {
		return
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		const attempts = 3
		var err error
		for i := 0; i < attempts; i++ {
			if i > 0 {
				time.Sleep(c.retryDelay * time.Duration(i))
			}
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			err = c.post(ctx, row)
			cancel()
			if err == nil {
				return
			}
		}
		c.log.Warn("google sheet append failed", "event", row.Event, "employee_id", row.EmployeeID,
			"work_date", row.WorkDate, "err", err.Error())
	}()
}

// Wait blocks until queued rows are delivered or given up (graceful shutdown, tests).
func (c *Client) Wait() {
	if c != nil {
		c.wg.Wait()
	}
}

func (c *Client) post(ctx context.Context, row Row) error {
	body, err := json.Marshal(struct {
		Secret string `json:"secret"`
		Row    Row    `json:"row"`
	}{c.secret, row})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	// The script replies {"ok":true} or {"ok":false,"error":"..."} (always HTTP 200).
	var r struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return fmt.Errorf("unexpected reply (is the web app deployed with access \"Anyone\"?)")
	}
	if !r.OK {
		return fmt.Errorf("script error: %s", r.Error)
	}
	return nil
}
