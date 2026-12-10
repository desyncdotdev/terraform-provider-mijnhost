// Package mijnhost is the client for the my.host API. It adds what every
// call needs: the token, a User-Agent, waiting on the rate limit, readable
// errors, one write at a time per collection and one read of a list for
// everything that needs it.
package mijnhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// DefaultBaseURL is the address of the my.host API.
const DefaultBaseURL = "https://mijn.host/api/v2"

// Client is safe for use by many resources at once.
type Client struct {
	http    *http.Client
	baseURL string
	token   string
	agent   string

	locks sync.Map // key -> *sync.Mutex
	lists sync.Map // address -> *list
}

// Config holds what New needs.
type Config struct {
	Token     string
	BaseURL   string
	UserAgent string

	// HTTPClient is used when set, for tests.
	HTTPClient *http.Client
	// MaxRetries is how often a request is tried again after 429, 502 or 503.
	MaxRetries int
}

// New returns a Client for cfg.
func New(cfg Config) (*Client, error) {
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	if _, err := url.Parse(cfg.BaseURL); err != nil {
		return nil, err
	}
	base := cfg.HTTPClient
	if base == nil {
		base = &http.Client{Timeout: 2 * time.Minute}
	}
	return &Client{
		http: &http.Client{
			Timeout:   base.Timeout,
			Transport: &retryTransport{next: transportOf(base), max: cfg.MaxRetries},
		},
		baseURL: trimSlash(cfg.BaseURL),
		token:   cfg.Token,
		agent:   cfg.UserAgent,
	}, nil
}

func trimSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}

// Do sends a request to a path of the API, such as /domains/contacts/12,
// and returns the answer, which is JSON or empty. body is sent as JSON; nil
// sends none. The provider knows the paths and the fields from the API
// description.
func (c *Client) Do(ctx context.Context, method, path string, query url.Values, body any) ([]byte, error) {
	u := c.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var in io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		in = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, in)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.agent != "" {
		req.Header.Set("User-Agent", c.agent)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	out, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	if err := Check(resp, out); err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(out)) > 0 && !json.Valid(out) {
		return nil, errors.New("my.host API: the answer could not be read (content type " + resp.Header.Get("Content-Type") + "); try again later")
	}
	return out, nil
}

// Get reads a path of the API.
func (c *Client) Get(ctx context.Context, path string, query url.Values) ([]byte, error) {
	return c.Do(ctx, http.MethodGet, path, query, nil)
}

// listTime is how long the answer of List is reused. A plan reads every
// DNS record of a domain at about the same moment; with this that is one
// request per domain instead of one per record.
const listTime = 30 * time.Second

type list struct {
	mu   sync.Mutex
	body []byte
	at   time.Time
}

// List reads a path like Get, and reuses the answer for a short time. It is
// for a list that many resources each look up one thing in. Every write
// through Lock makes the next List ask the API again.
func (c *Client) List(ctx context.Context, path string) ([]byte, error) {
	v, _ := c.lists.LoadOrStore(path, &list{})
	l := v.(*list)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.body != nil && time.Since(l.at) < listTime {
		return l.body, nil
	}
	body, err := c.Get(ctx, path, nil)
	if err != nil {
		return nil, err
	}
	l.body, l.at = body, time.Now()
	return body, nil
}

// Forget drops the saved answer of List for path, so the next read asks
// the API.
func (c *Client) Forget(path string) {
	if v, ok := c.lists.Load(path); ok {
		l := v.(*list)
		l.mu.Lock()
		l.body = nil
		l.mu.Unlock()
	}
}

// Lock makes the writes to one collection, such as the DNS records of a
// domain, run one after another: two changes at once could overwrite each
// other. It also drops the saved answer of List for the path, now and when
// the returned function is called to unlock.
func (c *Client) Lock(path string) func() {
	m, _ := c.locks.LoadOrStore(path, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	c.Forget(path)
	return func() {
		c.Forget(path)
		mu.Unlock()
	}
}

func transportOf(c *http.Client) http.RoundTripper {
	if c.Transport != nil {
		return c.Transport
	}
	return http.DefaultTransport
}

// Error is an answer from the API that is not 200.
type Error struct {
	Status    int
	Message   string
	RequestID string
}

func (e *Error) Error() string {
	msg := fmt.Sprintf("my.host API: %d %s", e.Status, e.Message)
	if e.RequestID != "" {
		msg += " (request " + e.RequestID + ")"
	}
	return msg
}

// IsNotFound reports whether err is a 404 from the API.
func IsNotFound(err error) bool {
	e, ok := err.(*Error)
	return ok && e.Status == http.StatusNotFound
}

// Check turns a response into an error unless it says the request worked.
func Check(resp *http.Response, body []byte) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	e := &Error{Status: resp.StatusCode, RequestID: resp.Header.Get("X-Request-Id")}
	var b struct {
		StatusDescription string `json:"status_description"`
	}
	if json.Unmarshal(body, &b) == nil && b.StatusDescription != "" {
		e.Message = b.StatusDescription
	} else {
		e.Message = http.StatusText(resp.StatusCode)
	}
	return e
}

// retryTransport waits and tries again on 429 (rate limit), 502 and 503, as
// the API documentation asks.
type retryTransport struct {
	next http.RoundTripper
	max  int
}

func (t *retryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		var err error
		if body, err = io.ReadAll(req.Body); err != nil {
			return nil, err
		}
		_ = req.Body.Close()
	}
	for attempt := 0; ; attempt++ {
		if body != nil {
			req.Body = io.NopCloser(bytes.NewReader(body))
		}
		resp, err := t.next.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		switch resp.StatusCode {
		case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable:
		default:
			return resp, nil
		}
		if attempt >= t.max {
			return resp, nil
		}
		// Back off 1, 2, 4… seconds plus up to half of that again, so
		// resources that were refused at the same moment do not all try
		// again at the same moment.
		wait := time.Duration(1<<attempt) * time.Second
		wait += time.Duration(rand.Int64N(int64(wait / 2)))
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 0 {
			wait = time.Duration(s) * time.Second
		}
		_ = resp.Body.Close()
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-time.After(wait):
		}
	}
}
