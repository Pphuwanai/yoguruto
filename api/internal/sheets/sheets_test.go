package sheets

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNilClientIsOff(t *testing.T) {
	c := New("", "s", nil)
	if c.Enabled() {
		t.Fatal("empty URL must disable the client")
	}
	c.Send(Row{Event: "check_in"}) // must not panic
	c.Wait()
}

func TestSendPostsSecretAndRow(t *testing.T) {
	var mu sync.Mutex
	var got struct {
		Secret string `json:"secret"`
		Row    Row    `json:"row"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("method %s, content-type %q", r.Method, r.Header.Get("Content-Type"))
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		_ = json.Unmarshal(b, &got)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "top-secret", nil)
	c.Send(Row{Event: "check_in", Name: "สมชาย", WorkDate: "2026-12-30", CheckIn: "09:58"})
	c.Wait()
	mu.Lock()
	defer mu.Unlock()
	if got.Secret != "top-secret" || got.Row.Name != "สมชาย" || got.Row.CheckIn != "09:58" || got.Row.WorkDate != "2026-12-30" {
		t.Fatalf("unexpected payload: %+v", got)
	}
}

// Apps Script answers POST with a 302; the result is fetched with GET from the redirect target.
func TestSendFollowsAppsScriptRedirect(t *testing.T) {
	var gets atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/exec", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/echo", http.StatusFound)
	})
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		gets.Add(1)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := New(srv.URL+"/exec", "s", nil)
	c.retryDelay = time.Millisecond
	c.Send(Row{Event: "approve"})
	c.Wait()
	if gets.Load() != 1 {
		t.Fatalf("redirect target hit %d times, want 1 (no retries on success)", gets.Load())
	}
}

func TestSendRetriesOnScriptError(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			_, _ = w.Write([]byte(`{"ok":false,"error":"busy"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "s", nil)
	c.retryDelay = time.Millisecond
	c.Send(Row{Event: "check_in"})
	c.Wait()
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
}

func TestSendGivesUpAfterThreeAttempts(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html>sign in</html>`)) // web app not shared with "Anyone"
	}))
	defer srv.Close()

	c := New(srv.URL, "s", nil)
	c.retryDelay = time.Millisecond
	c.Send(Row{Event: "check_in"})
	c.Wait()
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
}
