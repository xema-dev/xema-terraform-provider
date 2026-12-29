// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// orgIDAttribute is the organization a resource was made in, kept in state so
// that a provider speaking for another one is refused.
func orgIDAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		Computed:      true,
		Description:   "The organization it belongs to.",
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

// sameOrg refuses a resource the state holds for another organization than the
// provider's.
func sameOrg(c *client.Client, stateOrg types.String, diags *diag.Diagnostics) bool {
	if !known(stateOrg) || stateOrg.ValueString() == c.Org() {
		return true
	}
	if !c.OrgKnown() {
		diags.AddError("The provider's organization is not known yet",
			fmt.Sprintf("State holds the resource for the organization %s, and the provider's `org` comes from a value "+
				"that is not known until apply. Set `org` to a known value.", stateOrg.ValueString()))
		return false
	}
	diags.AddError("The resource belongs to another organization",
		fmt.Sprintf("State holds it for the organization %s and the provider speaks for %s. Check `org` (or "+
			"XEMA_ORG).", stateOrg.ValueString(), c.Org()))
	return false
}

// addAbsent reports a resource the service does not list. It is not taken as
// gone: the service keeps retired things listed, and creating it again could
// happen in the wrong organization.
func addAbsent(c *client.Client, diags *diag.Diagnostics, what string) {
	diags.AddError("The service does not list "+what,
		fmt.Sprintf("The provider speaks for the organization %s, which does not have %s. Nothing was changed and it "+
			"stays in state: check `org` (or XEMA_ORG). If it is really gone, take it out of the state.", c.Org(), what))
}
