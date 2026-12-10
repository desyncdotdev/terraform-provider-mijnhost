// Package mijnhost wraps the generated API client with what every call needs:
// the token, a User-Agent, waiting on the rate limit, readable errors and one
// write at a time per domain.
package mijnhost

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/apiclient"
)

// DefaultBaseURL is the address of the my.host API.
const DefaultBaseURL = "https://mijn.host/api/v2"

// Client is safe for use by many resources at once.
type Client struct {
	API *apiclient.ClientWithResponses

	http    *http.Client
	baseURL string
	prepare func(*http.Request)

	locks sync.Map // domain -> *sync.Mutex
	zones sync.Map // domain -> *zone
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
	base := cfg.HTTPClient
	if base == nil {
		base = &http.Client{Timeout: 2 * time.Minute}
	}
	hc := &http.Client{
		Timeout:   base.Timeout,
		Transport: &retryTransport{next: transportOf(base), max: cfg.MaxRetries},
	}
	prepare := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		req.Header.Set("Accept", "application/json")
		if cfg.UserAgent != "" {
			req.Header.Set("User-Agent", cfg.UserAgent)
		}
	}
	api, err := apiclient.NewClientWithResponses(cfg.BaseURL,
		apiclient.WithHTTPClient(hc),
		apiclient.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
			prepare(req)
			return nil
		}),
	)
	if err != nil {
		return nil, err
	}
	return &Client{API: api, http: hc, baseURL: strings.TrimRight(cfg.BaseURL, "/"), prepare: prepare}, nil
}

// Get reads a path of the API, such as /domains/contacts/12, and returns the
// answer, which is JSON. The generated data sources use it: they know the
// path and the fields of the answer from the API description.
func (c *Client) Get(ctx context.Context, path string, query url.Values) ([]byte, error) {
	u := c.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	c.prepare(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	if err := Check(resp, body); err != nil {
		return nil, err
	}
	if !json.Valid(body) {
		return nil, errUnreadable(resp.Header.Get("Content-Type"))
	}
	return body, nil
}

func transportOf(c *http.Client) http.RoundTripper {
	if c.Transport != nil {
		return c.Transport
	}
	return http.DefaultTransport
}

// LockDomain makes writes to one domain run one after another. The DNS
// endpoints change one record set at a time, and two changes at once could
// overwrite each other. Call the returned function to unlock.
func (c *Client) LockDomain(domain string) func() {
	m, _ := c.locks.LoadOrStore(strings.ToLower(domain), &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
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

// Check turns a response into an error unless it is 200. Pass the generated
// response's HTTPResponse and Body.
func Check(resp *http.Response, body []byte) error {
	if resp.StatusCode == http.StatusOK {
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
