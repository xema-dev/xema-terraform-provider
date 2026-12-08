// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

var (
	_ resource.Resource              = (*serviceConsentResource)(nil)
	_ resource.ResourceWithConfigure = (*serviceConsentResource)(nil)
)

type serviceConsentResource struct {
	client *client.Client
}

// NewServiceConsentResource is the factory registered with the provider.
func NewServiceConsentResource() resource.Resource {
	return &serviceConsentResource{}
}

// serviceConsentModel mirrors the consent right lent to a principal. The
// biome-host API has no read for it, so the observed fields are those the lend
// answered and Read keeps them.
type serviceConsentModel struct {
	ID              types.String `tfsdk:"id"`
	Principal       types.String `tfsdk:"principal"`
	LenderSubjectID types.String `tfsdk:"lender_subject_id"`
	DelegationState types.String `tfsdk:"delegation_state"`
	LentAt          types.String `tfsdk:"lent_at"`
	RunRootApproval types.String `tfsdk:"run_root_approval"`
}

func (r *serviceConsentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service_consent"
}

func (r *serviceConsentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	computed := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		Description: "The consent right an org administrator lends a service principal, so pipeline installs " +
			"settle a grant widening automatically (biome-host `serviceConsent.lend` and `serviceConsent.revoke`). " +
			"It needs the provider's `api_base_url`. The API admits the lend only for a person's own user token " +
			"holding `biome:service-consent.lend@1` (org administrators by default), never a service or delegation " +
			"token; the provider does not check the credential itself and shows the API's refusal as sent. The lend " +
			"rests on that administrator's own authority and ends when it is revoked or their rights end. The API " +
			"has no read, so the provider keeps what the lend answered and does not detect a revocation made " +
			"elsewhere. Destroying the resource revokes the lend.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "The principal id.",
				PlanModifiers: computed,
			},
			"principal": schema.StringAttribute{
				Required:      true,
				Description:   "The service principal id the right is lent to. A change replaces the lend.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"run_root_approval": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString("pipeline"),
				Description: "Who approves the run root of the installations this principal's pipeline applies: " +
					"`pipeline` (the default) lends the approval to the pipeline, accountable to the lending " +
					"administrator; `person` is the org's policy that a person approves. A change updates the lend in " +
					"place. Defaults to `pipeline` and is always sent: a lend replaces the previous one, so removing the attribute after `person` plans a change back to `pipeline`.",
				Validators: []validator.String{stringOneOfValidator{allowed: []string{"pipeline", "person"}}},
			},
			"lender_subject_id": schema.StringAttribute{
				Computed:      true,
				Description:   "Read-only: the administrator whose own authority the lend rests on.",
				PlanModifiers: computed,
			},
			"delegation_state": schema.StringAttribute{
				Computed:      true,
				Description:   "Read-only: the delegation state the lend answered with (`held` while live).",
				PlanModifiers: computed,
			},
			"lent_at": schema.StringAttribute{
				Computed:      true,
				Description:   "Read-only: when the lend was made.",
				PlanModifiers: computed,
			},
		},
	}
}

func (r *serviceConsentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

func (m *serviceConsentModel) apply(c *client.ServiceConsent) {
	m.ID = types.StringValue(c.Principal)
	m.Principal = types.StringValue(c.Principal)
	m.LenderSubjectID = types.StringValue(c.LenderSubjectID)
	m.DelegationState = types.StringValue(c.DelegationState)
	m.LentAt = types.StringValue(c.LentAt)
	m.setRunRootApproval(c)
}

// unacknowledged adds an error when a non-default run_root_approval was sent
// and the API's answer leaves it out: an older biome-host drops the field, so
// recording `person` would show a policy that is not in force. A sent
// `pipeline` the answer omits is what such a server does anyway, so it is
// accepted. updating says whether prior state survives the refusal.
func (m *serviceConsentModel) unacknowledged(c *client.ServiceConsent, updating bool, diags *diag.Diagnostics) bool {
	sent := m.runRootApprovalToSend()
	if sent == "" || sent == "pipeline" || c.RunRootApproval != "" {
		return false
	}
	detail := "The lend was sent with run_root_approval = \"" + sent + "\" but the answer does not state it, so this " +
		"biome-host release does not know the field and the policy is not in force. "
	if updating {
		detail += "The lend and Terraform's state are unchanged (the earlier approval policy stands); apply again " +
			"once biome-host accepts `runRootApproval`."
	} else {
		detail += "The lend itself is held on the server (under the pipeline policy) and Terraform has no state for " +
			"it: revoke it (`DELETE` the service consent) before retrying against a biome-host release that " +
			"accepts `runRootApproval`."
	}
	diags.AddAttributeError(path.Root("run_root_approval"), "The API did not acknowledge run_root_approval", detail)
	return true
}

// setRunRootApproval shows what the API answered; a server that states nothing
// leaves a configured value as it is and an unknown one null.
func (m *serviceConsentModel) setRunRootApproval(c *client.ServiceConsent) {
	switch {
	case c.RunRootApproval != "":
		m.RunRootApproval = types.StringValue(c.RunRootApproval)
	case m.RunRootApproval.IsUnknown():
		m.RunRootApproval = types.StringNull()
	}
}

// runRootApprovalToSend is the planned value, always sent (the default is
// `pipeline`); empty only for an unknown or null plan, which sends nothing.
func (m *serviceConsentModel) runRootApprovalToSend() string {
	if m.RunRootApproval.IsNull() || m.RunRootApproval.IsUnknown() {
		return ""
	}
	return m.RunRootApproval.ValueString()
}

func (r *serviceConsentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan serviceConsentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	c, err := r.client.LendServiceConsent(ctx, plan.Principal.ValueString(), plan.runRootApprovalToSend())
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, "Failed to lend service consent")
		return
	}
	if plan.unacknowledged(c, false, &resp.Diagnostics) {
		return
	}
	plan.apply(c)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Read keeps state: the biome-host API has no read operation for a lend.
func (r *serviceConsentResource) Read(_ context.Context, _ resource.ReadRequest, _ *resource.ReadResponse) {
}

// Update lends again with the new run-root approval: the API accepts the same
// administrator's lend again, so the right never lapses (no replace). The
// computed fields keep their state values.
func (r *serviceConsentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan serviceConsentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	c, err := r.client.LendServiceConsent(ctx, plan.Principal.ValueString(), plan.runRootApprovalToSend())
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, "Failed to update service consent")
		return
	}
	if plan.unacknowledged(c, true, &resp.Diagnostics) {
		return
	}
	plan.setRunRootApproval(c)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// serviceConsentNotLent is the code of the 404 the API answers when no lend stands.
const serviceConsentNotLent = "SERVICE_CONSENT_NOT_LENT"

// Delete revokes the lend. Only the API's own 404 SERVICE_CONSENT_NOT_LENT means
// none stands and is done; any other 404 (a wrong route, a gateway) is an error.
func (r *serviceConsentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state serviceConsentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.RevokeServiceConsent(ctx, state.Principal.ValueString())
	if err == nil {
		return
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound && apiErr.Code == serviceConsentNotLent {
		return
	}
	addGatewayError(&resp.Diagnostics, err, "Failed to revoke service consent")
}
