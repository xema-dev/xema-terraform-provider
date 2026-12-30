// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// addGatewayError adds a diagnostic for a failed call to a service reached
// through the gateway. A refusal by the API (a 4xx or 5xx with its envelope) is
// quoted as sent, with its status, code and message: the provider never
// re-interprets who may do what, the service decides. A call that never left
// (the `api_base_url` is missing) is added as is.
func addGatewayError(diags *diag.Diagnostics, err error, summary string) {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		diags.AddError(summary, fmt.Sprintf("The API refused the request: %s", apiErr.Error()))
		return
	}
	diags.AddError(summary, err.Error())
}

// addPlaceError is addGatewayError for a place to run and its runners, saying
// in plain words what the service's 403 and 404 mean there.
func addPlaceError(diags *diag.Diagnostics, err error, summary string) {
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) {
		addGatewayError(diags, err, summary)
		return
	}
	reason := ""
	switch apiErr.Status {
	case http.StatusForbidden:
		reason = "\nThis caller may not do this. A machine login may change its organization's own places and list, " +
			"add and drain their runners, never a member's own place or one of Xema's."
	case http.StatusNotFound:
		reason = "\nThe service did not find this for this caller. That does not mean it was removed: it may be " +
			"another organization's, a member's own or one of Xema's places. Check `org` and the place."
	}
	diags.AddError(summary, fmt.Sprintf("The API refused the request: %s%s", apiErr.Error(), reason))
}
