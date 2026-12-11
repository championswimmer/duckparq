// Package mcp exposes Duckparq's read-only REST API as Model Context Protocol
// tools. It talks to Duckparq exclusively through the REST API (a Backend), so
// it must never import the storage, query, ingest, tags or aggregate packages.
package mcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxBackendResponseBytes bounds how much of a REST response is buffered.
const maxBackendResponseBytes = 16 << 20

// ErrResponseTooLarge is returned by backends when a REST body exceeds the
// buffering limit.
var ErrResponseTooLarge = errors.New("duckparq response exceeds the buffering limit")

// Request is one REST call. Path is absolute, e.g. "/api/v1/services".
type Request struct {
	Method, Path string
	Query        url.Values
	Body         []byte
}

// Response is a REST answer: HTTP status and raw body.
type Response struct {
	Status int
	Body   []byte
}

// Backend carries REST calls to a Duckparq instance.
type Backend interface {
	Do(ctx context.Context, req Request) (Response, error)
}

type authCtxKey struct{}

// WithAuthorization stores the value of an Authorization header ("Bearer ...")
// in ctx so that a HandlerBackend can forward it to the in-process handler.
func WithAuthorization(ctx context.Context, header string) context.Context {
	return context.WithValue(ctx, authCtxKey{}, header)
}

// AuthorizationFrom returns the Authorization header value stored by
// WithAuthorization, or "".
func AuthorizationFrom(ctx context.Context) string {
	v, _ := ctx.Value(authCtxKey{}).(string)
	return v
}

// httpBackend talks to a remote Duckparq over HTTP(S).
type httpBackend struct {
	base   string
	token  string
	client *http.Client
}

// NewHTTPBackend returns a Backend that calls baseURL (which may carry a path
// prefix such as https://host/duckparq) and authenticates with
// "Authorization: Bearer token". A nil client gets a 30s timeout.
func NewHTTPBackend(baseURL, token string, client *http.Client) Backend {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &httpBackend{base: strings.TrimRight(strings.TrimSpace(baseURL), "/"), token: token, client: client}
}

func (b *httpBackend) Do(ctx context.Context, r Request) (Response, error) {
	target, err := url.JoinPath(b.base, r.Path)
	if err != nil {
		return Response{}, fmt.Errorf("invalid duckparq url: %w", err)
	}
	if len(r.Query) > 0 {
		target += "?" + r.Query.Encode()
	}
	var body io.Reader
	if len(r.Body) > 0 {
		body = bytes.NewReader(r.Body)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, target, body)
	if err != nil {
		return Response{}, err
	}
	req.Header.Set("Accept", "application/json")
	if len(r.Body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.token != "" {
		req.Header.Set("Authorization", "Bearer "+b.token)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBackendResponseBytes+1))
	if err != nil {
		return Response{}, err
	}
	if len(data) > maxBackendResponseBytes {
		return Response{}, ErrResponseTooLarge
	}
	return Response{Status: resp.StatusCode, Body: data}, nil
}

// handlerBackend dispatches into an in-process http.Handler.
type handlerBackend struct{ h http.Handler }

// NewHandlerBackend returns a Backend that dispatches directly into h. The
// credential is taken from ctx (see WithAuthorization), never from the tool
// arguments.
func NewHandlerBackend(h http.Handler) Backend { return handlerBackend{h: h} }

func (b handlerBackend) Do(ctx context.Context, r Request) (Response, error) {
	target := r.Path
	if len(r.Query) > 0 {
		target += "?" + r.Query.Encode()
	}
	var body io.Reader
	if len(r.Body) > 0 {
		body = bytes.NewReader(r.Body)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, target, body)
	if err != nil {
		return Response{}, err
	}
	if req.Body == nil {
		req.Body = http.NoBody // server-side requests always carry a non-nil Body
	}
	req.Host = "duckparq.internal"
	req.RemoteAddr = "@mcp"
	req.Header.Set("Accept", "application/json")
	if len(r.Body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth := AuthorizationFrom(ctx); auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := &recorder{header: http.Header{}, status: http.StatusOK}
	b.h.ServeHTTP(rec, req)
	if rec.overflow {
		return Response{}, ErrResponseTooLarge
	}
	return Response{Status: rec.status, Body: rec.body.Bytes()}, nil
}

// recorder is a minimal http.ResponseWriter (net/http/httptest is test-only).
type recorder struct {
	header   http.Header
	status   int
	wrote    bool
	body     bytes.Buffer
	overflow bool
}

func (r *recorder) Header() http.Header { return r.header }

func (r *recorder) WriteHeader(status int) {
	if !r.wrote {
		r.status, r.wrote = status, true
	}
}

func (r *recorder) Write(p []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	if r.body.Len()+len(p) > maxBackendResponseBytes {
		r.overflow = true
		return 0, ErrResponseTooLarge
	}
	return r.body.Write(p)
}
