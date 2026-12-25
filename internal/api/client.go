package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Client calls the daemon on its Unix socket.
type Client struct {
	hc *http.Client
}

// NewClient returns a client for the socket path.
func NewClient(socket string) *Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}
	return &Client{hc: &http.Client{Transport: tr, Timeout: 30 * time.Second}}
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://nixda"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &HTTPError{Code: resp.StatusCode, Msg: fmt.Sprintf("nixda daemon: %s %s: %s: %s", method, path,
			resp.Status, bytes.TrimSpace(msg))}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Metrics returns the metrics in the text format of Prometheus.
func (c *Client) Metrics(ctx context.Context) (string, error) {
	var t Text
	err := c.call(ctx, http.MethodGet, "/v1/metrics", nil, &t)
	return t.Text, err
}

// WorkerJournal returns the last lines of the journal of a worker (untrusted data: it comes from the worker).
func (c *Client) WorkerJournal(ctx context.Context, id string, lines int) (string, error) {
	var t Text
	err := c.call(ctx, http.MethodGet, "/v1/workers/"+url.PathEscape(id)+"/journal?lines="+strconv.Itoa(lines), nil, &t)
	return t.Text, err
}

// Acquire asks for a slot.
func (c *Client) Acquire(ctx context.Context, req AcquireRequest) (AcquireResponse, error) {
	var r AcquireResponse
	err := c.call(ctx, http.MethodPost, "/v1/acquire", req, &r)
	return r, err
}

// HTTPError is an answer of the daemon that is not 200.
type HTTPError struct {
	Code int
	Msg  string
}

func (e *HTTPError) Error() string { return e.Msg }

// ErrWorkerLost is the answer to a renewal when the worker of the lease is lost (HTTP 410).
var ErrWorkerLost = errors.New("the worker of the lease is lost")

// Renew extends a lease. It returns ErrWorkerLost when the worker of the lease is lost.
func (c *Client) Renew(ctx context.Context, lease string, r RenewRequest) error {
	err := c.call(ctx, http.MethodPost, "/v1/leases/"+url.PathEscape(lease)+"/renew", r, nil)
	var he *HTTPError
	if errors.As(err, &he) && he.Code == http.StatusGone {
		return ErrWorkerLost
	}
	return err
}

// Release ends a lease.
func (c *Client) Release(ctx context.Context, lease string, outcome Outcome) (ReleaseResponse, error) {
	var r ReleaseResponse
	err := c.call(ctx, http.MethodPost, "/v1/leases/"+url.PathEscape(lease)+"/release", ReleaseRequest{Outcome: outcome}, &r)
	return r, err
}

// Status returns the state of the daemon.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var s Status
	err := c.call(ctx, http.MethodGet, "/v1/status", nil, &s)
	return s, err
}

// WorkerAction sends drain or terminate for a worker.
func (c *Client) WorkerAction(ctx context.Context, id, action string) error {
	return c.call(ctx, http.MethodPost, "/v1/workers/"+url.PathEscape(id), WorkerAction{Action: action}, nil)
}
