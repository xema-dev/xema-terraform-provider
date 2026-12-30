// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	behindDirect  = `{"code":"AUTHORITY_PROJECTION_BEHIND","detail":"Retry shortly."}`
	behindRelayed = `{"code":"PEER_SERVICE_UNAVAILABLE","upstreamStatus":503,"upstreamCode":"AUTHORITY_PROJECTION_BEHIND"}`
)

// fakeClock replaces the client's clock: a pause advances it and is recorded.
type fakeClock struct {
	at    time.Time
	waits []time.Duration
}

func (f *fakeClock) drive(c *Client) *Client {
	c.now = func() time.Time { return f.at }
	c.pause = func(ctx context.Context, d time.Duration) error {
		f.waits = append(f.waits, d)
		f.at = f.at.Add(d)
		return ctx.Err()
	}
	return c
}

// refusingServer answers the first `refusals` requests 503 with body, then a
// role handle; bodies collects what each request sent.
func refusingServer(t *testing.T, refusals int, retryAfter, body string, bodies *[]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, _ := io.ReadAll(r.Body)
		*bodies = append(*bodies, string(sent))
		if len(*bodies) <= refusals {
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, body)
			return
		}
		writeData(w, Handle{Kind: "role", PhysicalID: "r-1"})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAuthorityBehindIsRetriedUntilItSucceeds(t *testing.T) {
	for name, tc := range map[string]struct {
		body, retryAfter string
		waits            []time.Duration
	}{
		"direct, backoff":      {behindDirect, "", []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}},
		"unread machine login": {`{"code":"MACHINE_LOGIN_CREATOR_UNREAD"}`, "", []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}},
		"relayed, Retry-After": {behindRelayed, "30", []time.Duration{30 * time.Second, 30 * time.Second, 30 * time.Second}},
	} {
		t.Run(name, func(t *testing.T) {
			var bodies []string
			srv := refusingServer(t, 3, tc.retryAfter, tc.body, &bodies)
			clock := &fakeClock{}
			c := clock.drive(New(srv.URL, "org", "tok", srv.Client()))

			h, err := c.Create(context.Background(), "role", map[string]any{"slug": "a"})
			if err != nil || h.PhysicalID != "r-1" {
				t.Fatalf("create: handle %+v, err %v", h, err)
			}
			if len(bodies) != 4 || bodies[0] == "" || bodies[3] != bodies[0] {
				t.Errorf("bodies = %q, want the same body four times", bodies)
			}
			if len(clock.waits) != len(tc.waits) {
				t.Fatalf("waits = %v, want %v", clock.waits, tc.waits)
			}
			for i, w := range tc.waits {
				if clock.waits[i] != w {
					t.Errorf("waits = %v, want %v", clock.waits, tc.waits)
				}
			}
		})
	}
}

func TestAuthorityBehindStopsAtTheBudget(t *testing.T) {
	var bodies []string
	srv := refusingServer(t, 1000, "60", behindRelayed, &bodies)
	clock := &fakeClock{}
	c := clock.drive(New(srv.URL, "org", "tok", srv.Client()))

	_, err := c.Create(context.Background(), "role", nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want an APIError", err)
	}
	for _, want := range []string{"AUTHORITY_PROJECTION_BEHIND", "4m0s"} {
		if !strings.Contains(err.Error(), want) || !strings.Contains(apiErr.Text(), want) {
			t.Errorf("err = %v, want it to name %q", err, want)
		}
	}
	if len(bodies) != 5 {
		t.Errorf("requests = %d, want 5", len(bodies))
	}
}

func TestAuthorityBehindStopsOnCancel(t *testing.T) {
	var bodies []string
	srv := refusingServer(t, 1000, "", behindDirect, &bodies)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := New(srv.URL, "org", "tok", srv.Client())
	c.pause = func(ctx context.Context, d time.Duration) error {
		cancel()
		return sleepContext(ctx, d)
	}

	_, err := c.Create(ctx, "role", nil)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "AUTHORITY_PROJECTION_BEHIND") {
		t.Fatalf("err = %v, want a cancellation naming the code", err)
	}
	if len(bodies) != 1 {
		t.Errorf("requests = %d, want 1", len(bodies))
	}
}

func TestAnotherUnavailableIsNotRetried(t *testing.T) {
	for _, body := range []string{
		`{"code":"ATTESTATION_KEYS_UNAVAILABLE"}`,
		`{"code":"PEER_SERVICE_UNAVAILABLE"}`,
		`{"code":"PEER_SERVICE_UNAVAILABLE","upstreamCode":"SOMETHING_ELSE"}`,
		`not json`,
	} {
		var bodies []string
		srv := refusingServer(t, 1000, "1", body, &bodies)
		clock := &fakeClock{}
		c := clock.drive(New(srv.URL, "org", "tok", srv.Client()))

		_, err := c.Create(context.Background(), "role", nil)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusServiceUnavailable {
			t.Errorf("%s: err = %v, want the 503", body, err)
		}
		if len(bodies) != 1 || len(clock.waits) != 0 {
			t.Errorf("%s: requests = %d, waits = %v, want one request", body, len(bodies), clock.waits)
		}
	}
}
