// Package driver turns scenario requests into HTTP calls, decides whether each response counts as a success,
// and extracts captured values. Requests are fully prepared before a burst so the burst itself only sends.
package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"invarik/engine/internal/jsonpath"
	"invarik/engine/internal/spec"
	"invarik/engine/internal/tmpl"
)

const maxBody = 1 << 20 // responses beyond 1 MiB are truncated

// Client sends scenario requests to the target.
type Client struct {
	base    string
	hc      *http.Client
	auth    map[string]spec.AuthHeader // values already env-expanded
	secrets []string
	render  *tmpl.Renderer
}

// New creates a client. auth values must already have ${ENV} expanded; they are redacted from all evidence.
func New(baseURL string, auth map[string]spec.AuthHeader, r *tmpl.Renderer, timeout time.Duration, maxConns int) *Client {
	c := &Client{
		base:   strings.TrimRight(baseURL, "/"),
		auth:   auth,
		render: r,
		hc: &http.Client{Timeout: timeout, Transport: &http.Transport{
			MaxIdleConns: maxConns, MaxIdleConnsPerHost: maxConns, MaxConnsPerHost: 0, IdleConnTimeout: 90 * time.Second,
		}},
	}
	for _, a := range auth {
		if a.Value != "" {
			c.secrets = append(c.secrets, a.Value)
			if _, tok, ok := strings.Cut(a.Value, " "); ok && len(tok) >= 6 {
				c.secrets = append(c.secrets, tok) // "Bearer xyz" -> also redact "xyz"
			}
		}
	}
	return c
}

// Prepared is a rendered request, ready to send.
type Prepared struct {
	Method  string
	URL     string
	Header  http.Header
	Body    []byte
	GraphQL bool
	Success *spec.Success
}

// Prepare renders a request with vars (templates in path, headers, JSON body, GraphQL query and variables).
func (c *Client) Prepare(req *spec.Request, success *spec.Success, vars map[string]any) (*Prepared, error) {
	p := &Prepared{Method: strings.ToUpper(req.Method), Header: http.Header{}, Success: success, GraphQL: req.GraphQL != nil}
	path, err := c.render.String(req.Path, vars)
	if err != nil {
		return nil, err
	}
	p.URL = c.base + path
	for k, v := range req.Headers {
		rv, err := c.render.String(v, vars)
		if err != nil {
			return nil, err
		}
		p.Header.Set(k, rv)
	}
	if req.Auth != "" {
		a, ok := c.auth[req.Auth]
		if !ok {
			return nil, fmt.Errorf("unknown auth %q", req.Auth)
		}
		p.Header.Set(a.Header, a.Value)
	}
	switch {
	case req.GraphQL != nil:
		if p.Method == "" {
			p.Method = http.MethodPost
		}
		q, err := c.render.String(req.GraphQL.Query, vars)
		if err != nil {
			return nil, err
		}
		gv, err := c.render.Value(map[string]any(req.GraphQL.Variables), vars)
		if err != nil {
			return nil, err
		}
		if p.Body, err = json.Marshal(map[string]any{"query": q, "variables": gv}); err != nil {
			return nil, err
		}
		p.Header.Set("Content-Type", "application/json")
	case req.JSON != nil:
		body, err := c.render.Value(req.JSON, vars)
		if err != nil {
			return nil, err
		}
		if p.Body, err = json.Marshal(body); err != nil {
			return nil, fmt.Errorf("encode json body: %w", err)
		}
		p.Header.Set("Content-Type", "application/json")
	}
	p.Header.Set("User-Agent", "invarik")
	return p, nil
}

// Result is one response (or transport failure) with the success decision.
type Result struct {
	Status   int
	Body     []byte
	JSON     any
	OK       bool
	Reason   string // why OK is false
	Start    time.Time
	Duration time.Duration
}

// Send performs the request and evaluates success.
func (c *Client) Send(ctx context.Context, p *Prepared) Result {
	req, err := http.NewRequestWithContext(ctx, p.Method, p.URL, bytes.NewReader(p.Body))
	if err != nil {
		return Result{Reason: "build request: " + err.Error(), Start: time.Now()}
	}
	req.Header = p.Header.Clone()
	start := time.Now()
	resp, err := c.hc.Do(req)
	if err != nil {
		return Result{Reason: "transport: " + c.Redact(err.Error()), Start: start, Duration: time.Since(start)}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	r := Result{Status: resp.StatusCode, Body: body, Start: start, Duration: time.Since(start)}
	if len(body) > 0 {
		d := json.NewDecoder(bytes.NewReader(body))
		d.UseNumber()
		var v any
		if d.Decode(&v) == nil {
			r.JSON = v
		}
	}
	r.OK, r.Reason = Evaluate(p, r.Status, r.JSON)
	return r
}

// Evaluate applies the success predicate (default: 2xx; GraphQL additionally requires no top-level $.errors).
func Evaluate(p *Prepared, status int, doc any) (bool, string) {
	s := p.Success
	if s == nil {
		s = &spec.Success{}
	}
	if !s.Status.Match(status) {
		want := "2xx"
		if len(s.Status) > 0 {
			want = strings.Join(s.Status, ",")
		}
		return false, fmt.Sprintf("status %d (want %s)", status, want)
	}
	if p.GraphQL {
		if vals, found, _ := jsonpath.Eval(doc, "$.errors"); found && len(vals) > 0 && !jsonpath.Empty(vals[0]) {
			return false, "GraphQL $.errors present"
		}
	}
	for _, jp := range s.JSONPathEmpty {
		vals, found, err := jsonpath.Eval(doc, jp)
		if err != nil {
			return false, err.Error()
		}
		for _, v := range vals {
			if found && !jsonpath.Empty(v) {
				return false, fmt.Sprintf("%s not empty: %s", jp, truncate(jsonpath.String(v), 120))
			}
		}
	}
	for _, jp := range s.JSONPathAbsent {
		if _, found, err := jsonpath.Eval(doc, jp); err != nil || found {
			return false, fmt.Sprintf("%s present", jp)
		}
	}
	for jp, want := range s.JSONPathEquals {
		vals, found, err := jsonpath.Eval(doc, jp)
		if err != nil || !found || len(vals) == 0 {
			return false, fmt.Sprintf("%s missing (want %q)", jp, want)
		}
		if got := jsonpath.String(vals[0]); got != want {
			return false, fmt.Sprintf("%s = %q (want %q)", jp, truncate(got, 80), want)
		}
	}
	return true, ""
}

// Capture extracts variables from a response. [*] paths capture a list.
func Capture(doc any, capture map[string]string) (map[string]any, error) {
	out := make(map[string]any, len(capture))
	for name, jp := range capture {
		vals, found, err := jsonpath.Eval(doc, jp)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, fmt.Errorf("capture %s: %s not found in response", name, jp)
		}
		if strings.Contains(jp, "[*]") {
			list := make([]any, len(vals))
			for i, v := range vals {
				list[i] = jsonpath.Scalar(v)
			}
			out[name] = list
			continue
		}
		out[name] = jsonpath.Scalar(vals[0])
	}
	return out, nil
}

// Warm opens n keep-alive connections (n concurrent HEAD requests to the base URL, released together) so the first
// burst doesn't pay TCP/TLS setup per actor, which would spread its requests apart and hide races. Response
// status is irrelevant; transport errors are returned.
func (c *Client) Warm(ctx context.Context, n int) error {
	errs := make(chan error, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		go func() {
			<-start
			req, err := http.NewRequestWithContext(ctx, http.MethodHead, c.base+"/", nil)
			if err != nil {
				errs <- err
				return
			}
			req.Header.Set("User-Agent", "invarik-warmup")
			resp, err := c.hc.Do(req)
			if err == nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
			errs <- err
		}()
	}
	close(start)
	var first error
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Redact removes credential values from text destined for logs and evidence files.
func (c *Client) Redact(s string) string {
	for _, sec := range c.secrets {
		s = strings.ReplaceAll(s, sec, "[REDACTED]")
	}
	return s
}

// Describe returns "METHOD /path" for evidence (URL relative to the base, redacted).
func (c *Client) Describe(p *Prepared) string {
	return p.Method + " " + c.Redact(strings.TrimPrefix(p.URL, c.base))
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// Truncate is exported for evidence formatting.
func Truncate(s string, n int) string { return truncate(s, n) }
