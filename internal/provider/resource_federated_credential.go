// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

var (
	_ resource.Resource                = (*federatedCredentialResource)(nil)
	_ resource.ResourceWithConfigure   = (*federatedCredentialResource)(nil)
	_ resource.ResourceWithImportState = (*federatedCredentialResource)(nil)
)

type federatedCredentialResource struct {
	client *client.Client
}

// NewFederatedCredentialResource is the factory registered with the provider.
func NewFederatedCredentialResource() resource.Resource {
	return &federatedCredentialResource{}
}

// federatedCredentialModel mirrors a federated credential of a service principal.
type federatedCredentialModel struct {
	ID                 types.String `tfsdk:"id"`
	ServicePrincipalID types.String `tfsdk:"service_principal_id"`
	Issuer             types.String `tfsdk:"issuer"`
	Subject            types.String `tfsdk:"subject"`
	Audience           types.String `tfsdk:"audience"`
	Claims             types.Map    `tfsdk:"claims"`
	Description        types.String `tfsdk:"description"`
	CreatedAt          types.String `tfsdk:"created_at"`
}

func (r *federatedCredentialResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_federated_credential"
}

func (r *federatedCredentialResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		Description: "A federated credential of a service principal created with `authentication = \"federated\"`: " +
			"the exact CI issuer and subject a pipeline presents to act as the principal, with no stored secret. " +
			"The issuer must be one the realm trusts in the deployment configuration; the service refuses any " +
			"other (`FEDERATED_ISSUER_NOT_TRUSTED`). The subject is matched byte for byte: a wildcard, glob or " +
			"blank subject is refused. The credential holds no secret, so nothing sensitive is stored in state. " +
			"Every argument replaces the credential. Destroy withdraws it: the next exchange under it is refused. " +
			"Import with `<service_principal_id>/<credential_id>`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "The credential id.",
				PlanModifiers: keep,
			},
			"service_principal_id": schema.StringAttribute{
				Required:      true,
				Description:   "The id of the federated service principal the credential acts as.",
				PlanModifiers: replace,
			},
			"issuer": schema.StringAttribute{
				Required: true,
				Description: "The exact `iss` of the CI platform's OIDC tokens, starting with `https://`. For GitHub " +
					"Actions it is `https://token.actions.githubusercontent.com`; for an Entra managed identity it is " +
					"`https://login.microsoftonline.com/<tenant>/v2.0`.",
				PlanModifiers: replace,
				Validators:    []validator.String{exactValueValidator{scheme: federatedIssuerScheme}},
			},
			"subject": schema.StringAttribute{
				Required: true,
				Description: "The exact `sub` the pipeline presents. For GitHub Actions, for example " +
					"`repo:<owner>/<repo>:environment:<env>`; for an Entra managed identity, its object id. No " +
					"wildcard or glob.",
				PlanModifiers: replace,
				Validators:    []validator.String{exactValueValidator{}},
			},
			"description": schema.StringAttribute{
				Optional:      true,
				Description:   "What the credential is for, at most 500 characters. Omit it rather than set it empty.",
				PlanModifiers: replace,
				Validators:    []validator.String{nonEmptyDescriptionValidator{}},
			},
			"audience": schema.StringAttribute{
				Required: true,
				Description: "The audience the pipeline's token must carry: the audience the realm declares for this issuer, or that " +
					"audience followed by `/` and more (for example `<audience>/<principal name>`; an Entra managed identity token carries the declared audience exactly, so give it no suffix). The service " +
					"judges which are allowed (`FEDERATED_AUDIENCE_NOT_ALLOWED`). The pipeline must request its OIDC " +
					"token for this same audience.",
				PlanModifiers: replace,
				Validators:    []validator.String{exactValueValidator{}},
			},
			"claims": schema.MapAttribute{
				Required:    true,
				ElementType: types.StringType,
				Description: "Exact claims the token must carry besides issuer and subject, 1 to 10 entries; each key " +
					"and value is matched byte for byte, with no wildcard. GitHub Actions: `repository_id` and " +
					"`repository_owner_id`. Entra: `oid`, the identity's object id. Too few claims to pin the caller is refused " +
					"(`FEDERATED_CLAIMS_INSUFFICIENT`).",
				PlanModifiers: []planmodifier.Map{mapplanmodifier.RequiresReplace()},
				Validators:    []validator.Map{exactClaimsValidator{}},
			},
			"created_at": schema.StringAttribute{
				Computed:      true,
				Description:   "When the credential was bound.",
				PlanModifiers: keep,
			},
		},
	}
}

func (r *federatedCredentialResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

// apply copies the service's view of the credential onto m.
func (m *federatedCredentialModel) apply(c *client.FederatedCredential) diag.Diagnostics {
	m.ID = types.StringValue(c.ID)
	m.ServicePrincipalID = types.StringValue(c.PrincipalID)
	m.Issuer = types.StringValue(c.Issuer)
	m.Subject = types.StringValue(c.Subject)
	m.Description = types.StringNull()
	if c.Description != nil {
		m.Description = strOrNull(*c.Description)
	}
	m.Audience = types.StringValue(c.Audience)
	claims, diags := types.MapValueFrom(context.Background(), types.StringType, c.Claims)
	m.Claims = claims
	m.CreatedAt = types.StringValue(c.CreatedAt)
	return diags
}

func (r *federatedCredentialResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan federatedCredentialModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	claims := map[string]string{}
	resp.Diagnostics.Append(plan.Claims.ElementsAs(ctx, &claims, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	key, err := newIdempotencyKey()
	if err != nil {
		resp.Diagnostics.AddError("Failed to bind federated credential", err.Error())
		return
	}
	created, err := r.client.CreateFederatedCredential(ctx, plan.ServicePrincipalID.ValueString(), client.FederatedCredentialInput{
		Issuer:      plan.Issuer.ValueString(),
		Subject:     plan.Subject.ValueString(),
		Audience:    plan.Audience.ValueString(),
		Claims:      claims,
		Description: optString(plan.Description),
	}, key)
	if err != nil {
		resp.Diagnostics.AddError("Failed to bind federated credential", err.Error())
		return
	}
	resp.Diagnostics.Append(plan.apply(created)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *federatedCredentialResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state federatedCredentialModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	got, err := r.client.ReadFederatedCredential(ctx, state.ServicePrincipalID.ValueString(), state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read federated credential", err.Error())
		return
	}
	resp.Diagnostics.Append(state.apply(got)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never reached: every argument replaces the credential.
func (r *federatedCredentialResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Federated credentials cannot change in place",
		"Every argument replaces the credential; this is a provider defect.")
}

// Delete withdraws the credential; one that is already gone is done.
func (r *federatedCredentialResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state federatedCredentialModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteFederatedCredential(ctx, state.ServicePrincipalID.ValueString(), state.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Failed to withdraw federated credential", err.Error())
	}
}

func (r *federatedCredentialResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	principalID, credentialID, ok := strings.Cut(req.ID, "/")
	if !ok || principalID == "" || credentialID == "" || strings.Contains(credentialID, "/") {
		resp.Diagnostics.AddError("Invalid import id",
			"Use <service_principal_id>/<credential_id>; got "+req.ID+".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("service_principal_id"), principalID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), credentialID)...)
}
