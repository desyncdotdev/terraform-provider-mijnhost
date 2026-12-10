package mijnhost

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := New(Config{Token: "mh_pat_test", BaseURL: srv.URL + "/", UserAgent: "test-agent", MaxRetries: 2})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDo(t *testing.T) {
	var got *http.Request
	var sent []byte
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		got = r
		sent, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"status": 200, "data": {"id": 7}}`))
	})
	out, err := c.Do(context.Background(), http.MethodPost, "/domains/contacts", map[string][]string{"a": {"b c"}}, map[string]any{"name": "me"})
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(out) || !strings.Contains(string(out), `"id": 7`) {
		t.Errorf("answer: %s", out)
	}
	if got.URL.RequestURI() != "/domains/contacts?a=b+c" || got.Method != http.MethodPost {
		t.Errorf("request: %s %s", got.Method, got.URL.RequestURI())
	}
	if got.Header.Get("Authorization") != "Bearer mh_pat_test" || got.Header.Get("User-Agent") != "test-agent" || got.Header.Get("Content-Type") != "application/json" {
		t.Errorf("headers: %v", got.Header)
	}
	if string(sent) != `{"name":"me"}` {
		t.Errorf("body: %s", sent)
	}
}

func TestDoErrors(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gone":
			w.Header().Set("X-Request-Id", "req-1")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"status": 404, "status_description": "Template not found"}`))
		case "/html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>Maintenance</html>"))
		case "/empty":
			w.WriteHeader(http.StatusNoContent)
		}
	})
	_, err := c.Get(context.Background(), "/gone", nil)
	if !IsNotFound(err) || err.Error() != "my.host API: 404 Template not found (request req-1)" {
		t.Errorf("got %v", err)
	}
	if _, err := c.Get(context.Background(), "/html", nil); err == nil || !strings.Contains(err.Error(), "could not be read (content type text/html)") {
		t.Errorf("got %v", err)
	}
	// A request can work without an answer.
	if out, err := c.Do(context.Background(), http.MethodDelete, "/empty", nil, nil); err != nil || len(out) != 0 {
		t.Errorf("got %q, %v", out, err)
	}
}

func TestDoWaitsOnTheRateLimit(t *testing.T) {
	calls := 0
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		body, _ := io.ReadAll(r.Body)
		_, _ = w.Write(body)
	})
	out, err := c.Do(context.Background(), http.MethodPut, "/x", nil, map[string]any{"a": 1})
	if err != nil || string(out) != `{"a":1}` || calls != 3 {
		t.Errorf("got %s, %v after %d calls", out, err, calls)
	}
}

// List asks the API once for everything that reads the same list, until a
// write to it.
func TestList(t *testing.T) {
	calls := map[string]int{}
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls[r.URL.Path]++
		_, _ = w.Write([]byte(`{"data": {"records": []}}`))
	})
	ctx := context.Background()
	for range 3 {
		if _, err := c.List(ctx, "/domains/example.nl/dns"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.List(ctx, "/domains/example.com/dns"); err != nil {
		t.Fatal(err)
	}
	if calls["/domains/example.nl/dns"] != 1 || calls["/domains/example.com/dns"] != 1 {
		t.Errorf("calls: %v", calls)
	}
	unlock := c.Lock("/domains/example.nl/dns")
	if _, err := c.List(ctx, "/domains/example.nl/dns"); err != nil {
		t.Fatal(err)
	}
	unlock()
	if _, err := c.List(ctx, "/domains/example.nl/dns"); err != nil {
		t.Fatal(err)
	}
	if calls["/domains/example.nl/dns"] != 3 || calls["/domains/example.com/dns"] != 1 {
		t.Errorf("calls after a write: %v", calls)
	}
}
