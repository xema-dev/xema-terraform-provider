// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// The state shape of the removed xema_role_assignment resource, frozen so a
// `moved {}` block can still read it into xema_authorization_binding. It is
// read-only: nothing creates this resource any more, and the shape never
// changes. Delete this file together with the MoveState of
// xema_authorization_binding when no supported release carries the old state.

// roleAssignmentPrincipalModel is the principal holding the role: `{ kind, ref }`.
type roleAssignmentPrincipalModel struct {
	Kind types.String `tfsdk:"kind"`
	Ref  types.String `tfsdk:"ref"`
}

// roleAssignmentModel is the state of an xema_role_assignment. The id is the
// binding id, which xema_authorization_binding keeps.
//
// Deprecated: compatibility code. It moves state written by the removed
// xema_role_assignment (provider < v1.0.0) onto bindings through `moved {}`.
// Provider v2.0.0 deletes it, once every user has applied on v1.x.
// @deprecated retires in provider v2.0.0.
type roleAssignmentModel struct {
	ID             types.String                  `tfsdk:"id"`
	DefinitionID   types.String                  `tfsdk:"definition_id"`
	Principal      *roleAssignmentPrincipalModel `tfsdk:"principal"`
	ScopeRef       types.String                  `tfsdk:"scope_ref"`
	EnvironmentRef types.String                  `tfsdk:"environment_ref"`
	Until          types.String                  `tfsdk:"until"`
}

// roleAssignmentStateSchema is the schema the state of an xema_role_assignment
// was written with: the attribute names and types decode it.
//
// Deprecated: compatibility code. It moves state written by the removed
// xema_role_assignment (provider < v1.0.0) onto bindings through `moved {}`.
// Provider v2.0.0 deletes it, once every user has applied on v1.x.
// @deprecated retires in provider v2.0.0.
func roleAssignmentStateSchema() schema.Schema {
	return schema.Schema{
		Attributes: map[string]schema.Attribute{
			"id":            schema.StringAttribute{Computed: true},
			"definition_id": schema.StringAttribute{Required: true},
			"principal": schema.SingleNestedAttribute{
				Required: true,
				Attributes: map[string]schema.Attribute{
					"kind": schema.StringAttribute{Required: true},
					"ref":  schema.StringAttribute{Required: true},
				},
			},
			"scope_ref":       schema.StringAttribute{Optional: true, Computed: true},
			"environment_ref": schema.StringAttribute{Optional: true},
			"until":           schema.StringAttribute{Optional: true},
		},
	}
}
