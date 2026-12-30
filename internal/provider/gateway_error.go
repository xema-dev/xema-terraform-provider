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

// machineLoginPlaceActs is what the 403 of a place says a machine login may do.
// docs/resources/execution_target.md lists the operations.
const machineLoginPlaceActs = "change its organization's own places and list, add and drain their runners"

// machineLoginRetire says what a machine login needs to destroy a place.
const machineLoginRetire = "`terraform destroy` of a place by a machine login needs a Xema that allows it and is " +
	"refused before; until then a person retires the place in Xema."

// machineLoginWrite says what a machine login needs to create or change a place.
const machineLoginWrite = "Creating or changing a place by a machine login needs a Xema that allows it and is " +
	"refused before; until then a person does it in Xema."

// codeShutPersonOnly refuses a machine login that would shut a place or bring a
// revoked one back.
const codeShutPersonOnly = "EXECUTION_TARGET_SHUT_PERSON_ONLY"

// codeOrgDefaultPlace refuses a change to an organization's default place,
// which the platform manages.
const codeOrgDefaultPlace = "EXECUTION_TARGET_ORG_DEFAULT_MANAGED"

// addPlaceError is addGatewayError for a place to run and its runners, saying
// in plain words what the service's 403 and 404 mean there. platform says the
// call was on the platform's runner routes, which a provider with no `org` uses.
func addPlaceError(diags *diag.Diagnostics, platform bool, err error, summary string) {
	addPlaceRefusal(diags, platform, err, summary, "")
}

// addPlaceActError is addPlaceError for an act on a place; note says what a
// machine login needs for that act.
func addPlaceActError(diags *diag.Diagnostics, err error, summary, note string) {
	addPlaceRefusal(diags, false, err, summary, note)
}

func addPlaceRefusal(diags *diag.Diagnostics, platform bool, err error, summary, note string) {
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) {
		addGatewayError(diags, err, summary)
		return
	}
	reason := ""
	switch {
	case apiErr.Status == http.StatusForbidden && apiErr.Code == codeOrgDefaultPlace:
		reason = "This is the organization's default place, which the platform manages: the organization's " +
			"administrators and machine logins may not change or retire it."
	case apiErr.Status == http.StatusForbidden && apiErr.Code == codeShutPersonOnly:
		reason = "Shutting a place, and turning a revoked one on again, are a person's acts: a person does it in Xema."
	case apiErr.Status == http.StatusForbidden && platform:
		reason = "The platform's runner routes are for a person the service admits, never a machine login. To manage " +
			"an organization's runners, set the provider `org`."
	case apiErr.Status == http.StatusForbidden:
		reason = "This caller may not do this. A machine login may " + machineLoginPlaceActs +
			", never a member's own place or one of Xema's."
		if note != "" {
			reason += " " + note
		}
	case apiErr.Status == http.StatusNotFound:
		where := "it may be another organization's, a member's own or one of Xema's places. Check `org` and the place."
		if platform {
			where = "the provider has no `org`, so it asked the platform's routes, which do not hold an organization's " +
				"places. Check `org` and the place."
		}
		reason = "The service did not find this for this caller. That does not mean it was removed: " + where +
			" A Xema too old to have this route answers the same."
	}
	if reason != "" {
		reason = "\n" + reason
	}
	diags.AddError(summary, fmt.Sprintf("The API refused the request: %s%s", apiErr.Error(), reason))
}
