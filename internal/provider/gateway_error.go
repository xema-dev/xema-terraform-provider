// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"errors"
	"fmt"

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
