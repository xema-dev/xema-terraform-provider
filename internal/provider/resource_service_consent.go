// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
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
}

func (r *serviceConsentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan serviceConsentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	c, err := r.client.LendServiceConsent(ctx, plan.Principal.ValueString())
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, "Failed to lend service consent")
		return
	}
	plan.apply(c)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Read keeps state: the biome-host API has no read operation for a lend.
func (r *serviceConsentResource) Read(_ context.Context, _ resource.ReadRequest, _ *resource.ReadResponse) {
}

// Update is never planned: the principal requires replacement and the rest is computed.
func (r *serviceConsentResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Service consents are immutable",
		"A lend has no field to change; a different principal replaces the resource.")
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
