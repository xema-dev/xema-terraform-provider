// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// authorization-api refuses an authority write with 503
// AUTHORITY_PROJECTION_BEHIND, before doing anything, until the org's bindings
// are re-derived (right after an uninstall, for one). Sending the same request
// again is therefore safe, for a write too. The control plane relays that
// refusal as 503 PEER_SERVICE_UNAVAILABLE with the service's code in
// `upstreamCode`.
const (
	codeAuthorityProjectionBehind = "AUTHORITY_PROJECTION_BEHIND"
	codePeerServiceUnavailable    = "PEER_SERVICE_UNAVAILABLE"
	// A service that cannot read who a machine login is refuses its write
	// with this 503, before writing anything.
	codeMachineLoginCreatorUnread = "MACHINE_LOGIN_CREATOR_UNREAD"

	// authorityRetryBudget bounds the retries of one request, from its first
	// refusal; a context deadline or cancellation ends them sooner. Terraform
	// sets no deadline on a resource operation, so without it a projection
	// that never catches up would hang the apply.
	authorityRetryBudget = 5 * time.Minute

	// The backoff of a refusal that carries no Retry-After doubles from the
	// first value up to the second.
	authorityFirstBackoff = time.Second
	authorityMaxBackoff   = 10 * time.Second
)

// retryableCode returns the code of a refusal that is safe to send again: that
// one, direct or relayed, or an unreadable machine login. No other 503 has one.
func (e *APIError) retryableCode() string {
	switch {
	case e.Status != http.StatusServiceUnavailable:
		return ""
	case e.Code == codeAuthorityProjectionBehind || e.Code == codeMachineLoginCreatorUnread:
		return e.Code
	case e.Code == codePeerServiceUnavailable && e.UpstreamCode == codeAuthorityProjectionBehind:
		return e.UpstreamCode
	default:
		return ""
	}
}

// giveUp records on the refusal how long it was retried and, when the context
// ended the wait, why. The refusal stays the error, so every diagnostic that
// quotes it says so.
func (e *APIError) giveUp(waited time.Duration, cause error) *APIError {
	e.retryNote = fmt.Sprintf("still %s after retrying for %s", e.retryableCode(), waited.Round(time.Second))
	if cause != nil {
		e.retryNote += ": " + cause.Error()
		e.cause = cause
	}
	return e
}

// send performs one request and returns the 2xx answer's status and raw body,
// sending it again while the answer is a retryable refusal. A non-2xx answer is
// the APIError.
func (c *Client) send(ctx context.Context, method, url string, headers map[string]string, body any, withOrg bool) (response, []byte, error) {
	payload, err := encodeBody(body)
	if err != nil {
		return response{}, nil, err
	}
	var (
		refused *APIError
		since   time.Time
		backoff = authorityFirstBackoff
	)
	for {
		res, raw, err := c.roundTrip(ctx, method, url, headers, payload, withOrg)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.retryableCode() == "" {
			// The context ending a re-sent request still reports the refusal.
			if err != nil && refused != nil && ctx.Err() != nil {
				return response{}, nil, refused.giveUp(c.now().Sub(since), ctx.Err())
			}
			return res, raw, err
		}
		if refused == nil {
			since = c.now()
		}
		refused = apiErr

		wait := res.retryAfter
		if wait < 0 {
			wait = backoff
			backoff = min(2*backoff, authorityMaxBackoff)
		}
		// A `Retry-After: 0` must not turn into a busy loop.
		wait = max(wait, authorityFirstBackoff)
		waited := c.now().Sub(since)
		if waited+wait >= authorityRetryBudget {
			return response{}, nil, refused.giveUp(waited, nil)
		}
		tflog.Info(ctx, "the service cannot judge the request yet, retrying", map[string]any{
			"code":        apiErr.retryableCode(),
			"method":      method,
			"url":         url,
			"retry_after": wait.String(),
		})
		if err := c.pause(ctx, wait); err != nil {
			return response{}, nil, refused.giveUp(c.now().Sub(since), err)
		}
	}
}

// sleepContext waits for d, or returns ctx's error as soon as it ends.
func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
