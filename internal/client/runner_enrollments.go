// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	neturl "net/url"
)

// RunnerEnrollment is a runner enrolled on a place as the list answers it.
type RunnerEnrollment struct {
	ID            string `json:"id"`
	ObservedState string `json:"observedState"`
}

func runnerEnrollmentsPath(targetID string) string {
	return "/runtimes/" + neturl.PathEscape(targetID) + "/enrollments"
}

// ListRunnerEnrollments lists every runner enrolled on a place, revoked ones included.
func (c *Client) ListRunnerEnrollments(ctx context.Context, targetID string) ([]RunnerEnrollment, error) {
	return listServicePages[RunnerEnrollment](ctx, c, serviceBiomeHostAPI, runnerEnrollmentsPath(targetID), true)
}
