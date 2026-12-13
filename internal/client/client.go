// Package client talks to the private API of UniFi Drive on a UniFi NAS.
//
// What is known about the API (read from the JavaScript bundle of the Drive
// web application; it is undocumented and may change with any firmware):
//
//   - The console (unifi-core) opens a session with POST /api/auth/login.
//     It returns a session cookie and an X-CSRF-Token header. Every write
//     must send that token back; any response may carry a renewed one.
//   - unifi-core then forwards the session user to Drive. An API key
//     (X-API-KEY) carries no user, and Drive answers 403 "invalid auth user
//     ID". This client therefore does NOT use API keys.
//   - Drive prefix: /proxy/drive/api/v1.
//   - Response envelope: {"err":null|{...},"type":"single","data":...}.
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"sync"
	"time"
)

const (
	loginPath  = "/api/auth/login"
	apiPrefix  = "/proxy/drive/api/v1"
	csrfHeader = "X-CSRF-Token"
	// unifi-core sometimes returns the renewed token under this name.
	csrfHeaderUpdated = "X-Updated-Csrf-Token"

	// errorExcerptLen is the maximum number of response body bytes kept in
	// an APIError when the envelope carries no message.
	errorExcerptLen = 500
)

// Config describes how to connect to the NAS.
type Config struct {
	// Base URL, for example https://192.0.2.10 (no trailing slash).
	URL string
	// Local UniFi OS account, administrator of the Drive application only,
	// without MFA.
	Username string
	Password string
	// PEM certificate of the authority that signs the NAS certificate.
	// Empty: system trust store.
	CAPEM []byte
	// Do not verify the NAS certificate. Avoid: use only when CAPEM cannot
	// be obtained.
	InsecureSkipVerify bool
	// Timeout of a single request. 0 means 30 s.
	Timeout time.Duration
}

// Client is safe for concurrent use.
type Client struct {
	url  string
	cfg  Config
	http *http.Client

	mu       sync.Mutex // protects csrf, loggedIn, gen
	csrf     string
	loggedIn bool
	gen      uint64 // number of the current session

	// loginMu: a single login at a time. Terraform runs up to 10 calls in
	// parallel; without this lock, each one would open its own session.
	loginMu sync.Mutex
	// loginErr: first login rejection from the NAS (account, password).
	// Kept for the whole life of the client: never retried, so that 10
	// parallel attempts cannot lock the account.
	loginErr error
}

// APIError is an error returned by the NAS.
type APIError struct {
	Status  int
	Code    string
	Message string
	Path    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("unifidrive %s: HTTP %d %s %s", e.Path, e.Status, e.Code, e.Message)
}

// New builds a client. It does not log in yet.
func New(cfg Config) (*Client, error) {
	if cfg.URL == "" {
		return nil, errors.New("unifidrive: missing URL (url attribute or UNIFIDRIVE_URL)")
	}
	if !strings.HasPrefix(strings.ToLower(cfg.URL), "https://") {
		return nil, errors.New("unifidrive: the URL must start with https:// (the password would otherwise travel in clear text)")
	}
	if cfg.Username == "" || cfg.Password == "" {
		return nil, errors.New("unifidrive: missing username or password (UNIFIDRIVE_USERNAME, UNIFIDRIVE_PASSWORD)")
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if len(cfg.CAPEM) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(cfg.CAPEM) {
			return nil, errors.New("unifidrive: unreadable CA certificate")
		}
		tlsCfg.RootCAs = pool
	}
	if cfg.InsecureSkipVerify {
		tlsCfg.InsecureSkipVerify = true //nolint:gosec // explicit, documented user choice
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	return &Client{
		url: strings.TrimRight(cfg.URL, "/"),
		cfg: cfg,
		http: &http.Client{
			Timeout: timeout,
			Jar:     jar,
			// No proxy: the password must only ever go to the NAS.
			Transport: &http.Transport{TLSClientConfig: tlsCfg, Proxy: nil},
			// A redirect to the login page must be seen, not followed.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Login opens a new session, unconditionally.
func (c *Client) Login(ctx context.Context) error {
	c.loginMu.Lock()
	defer c.loginMu.Unlock()
	return c.login(ctx)
}

// loginIfStale opens a session only if nobody has done so since session
// number seenGen. Avoids bursts of logins.
func (c *Client) loginIfStale(ctx context.Context, seenGen uint64) error {
	c.loginMu.Lock()
	defer c.loginMu.Unlock()
	c.mu.Lock()
	already := c.loggedIn && c.gen != seenGen
	c.mu.Unlock()
	if already {
		return nil
	}
	return c.login(ctx)
}

// login performs the login request. Call with loginMu held.
func (c *Client) login(ctx context.Context) error {
	if c.loginErr != nil {
		return c.loginErr
	}
	body, _ := json.Marshal(map[string]any{
		"username":   c.cfg.Username,
		"password":   c.cfg.Password,
		"rememberMe": false,
		"token":      "",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+loginPath, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("unifidrive: login: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		// Never include the body: it could hint at the account.
		e := &APIError{Status: resp.StatusCode, Code: "login", Message: "login rejected (account, password, MFA?)", Path: loginPath}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			c.loginErr = e
		}
		return e
	}
	token := csrfToken(resp.Header)
	if token == "" {
		return &APIError{Status: resp.StatusCode, Code: "csrf", Message: "no X-CSRF-Token in the login response", Path: loginPath}
	}
	c.mu.Lock()
	c.csrf = token
	c.loggedIn = true
	c.gen++
	c.mu.Unlock()
	return nil
}

func csrfToken(h http.Header) string {
	if v := h.Get(csrfHeaderUpdated); v != "" {
		return v
	}
	return h.Get(csrfHeader)
}

// envelope is the common shape of Drive responses.
type envelope struct {
	Err *struct {
		Msg  string `json:"msg"`
		Code string `json:"code"`
	} `json:"err"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// call sends a request to Drive and decodes `data` into out (may be nil).
func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	c.mu.Lock()
	loggedIn, gen := c.loggedIn, c.gen
	c.mu.Unlock()
	if !loggedIn {
		if err := c.loginIfStale(ctx, gen); err != nil {
			return err
		}
		c.mu.Lock()
		gen = c.gen
		c.mu.Unlock()
	}
	err := c.do(ctx, method, path, in, out)
	var e *APIError
	if errors.As(err, &e) && e.Status == http.StatusUnauthorized {
		// Session expired: a single retry, and a single new login even if
		// several calls see the 401 at the same time.
		if err := c.loginIfStale(ctx, gen); err != nil {
			return err
		}
		return c.do(ctx, method, path, in, out)
	}
	return err
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url+apiPrefix+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.mu.Lock()
	if c.csrf != "" {
		req.Header.Set(csrfHeader, c.csrf)
	}
	c.mu.Unlock()

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("unifidrive %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if v := csrfToken(resp.Header); v != "" {
		c.mu.Lock()
		c.csrf = v
		c.mu.Unlock()
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	var env envelope
	noEnvelope := false
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &env); err != nil {
			return &APIError{Status: resp.StatusCode, Code: "json", Message: "unreadable response", Path: path}
		}
		// Some routes (GET /drives) answer without the envelope: no "data",
		// "err" or "type" key at the top level.
		var keys map[string]json.RawMessage
		if json.Unmarshal(raw, &keys) == nil {
			_, d := keys["data"]
			_, e := keys["err"]
			_, ty := keys["type"]
			noEnvelope = !d && !e && !ty
		}
	}
	if resp.StatusCode >= 300 || env.Err != nil {
		// A body that is not valid JSON was already handled above.
		e := &APIError{Status: resp.StatusCode, Path: path}
		if env.Err != nil {
			e.Code, e.Message = env.Err.Code, env.Err.Msg
		}
		if e.Message == "" && len(raw) > 0 {
			// Error without a message in the envelope (the NAS answers some
			// 400s this way): keep a truncated body to explain the rejection.
			e.Message = excerpt(raw, errorExcerptLen)
		}
		return e
	}
	if out != nil && noEnvelope {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("unifidrive %s: unreadable response: %w", path, err)
		}
		return nil
	}
	if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("unifidrive %s: unreadable data: %w", path, err)
		}
	}
	return nil
}

// excerpt returns at most n bytes of the body, on a single line.
func excerpt(b []byte, n int) string {
	if len(b) > n {
		b = b[:n]
	}
	return strings.Join(strings.Fields(string(b)), " ")
}
