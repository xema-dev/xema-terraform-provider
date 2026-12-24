// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

// Which version a biome install moves to: release channel, follow, pin and
// update mode. Every attribute is optional and an unset one is never written.
//
// `channel` is a choice a person may override: state keeps the configured value
// and Read never takes it from the server, so it is written only when the
// configuration changes. `follow`, `pinned`, `pin_digest`, `pin_owed_fix` and
// `update_mode` read back from the server, but only once the configuration
// states them.

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

var (
	_ resource.ResourceWithValidateConfig = (*biomeInstallResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*biomeInstallResource)(nil)
)

var biomeInstallUpdateModes = []string{"auto", "ask-on-widen", "manual"}

var owedFixAttrTypes = map[string]attr.Type{"ref": types.StringType, "owner": types.StringType, "reason": types.StringType}

// biomeInstallVersionModel is the version part of biomeInstallModel.
type biomeInstallVersionModel struct {
	Channel         types.String `tfsdk:"channel"`
	DeclaredChannel types.String `tfsdk:"declared_channel"`
	Follow          types.Bool   `tfsdk:"follow"`
	Pinned          types.Bool   `tfsdk:"pinned"`
	PinDigest       types.String `tfsdk:"pin_digest"`
	PinOwedFix      types.Object `tfsdk:"pin_owed_fix"`
	UpdateMode      types.String `tfsdk:"update_mode"`
}

// unmanagedVersion is the model of an install that states no version attribute.
func unmanagedVersion() biomeInstallVersionModel {
	return biomeInstallVersionModel{
		Channel:         types.StringNull(),
		DeclaredChannel: types.StringNull(),
		Follow:          types.BoolNull(),
		Pinned:          types.BoolNull(),
		PinDigest:       types.StringNull(),
		PinOwedFix:      types.ObjectNull(owedFixAttrTypes),
		UpdateMode:      types.StringNull(),
	}
}

func (m biomeInstallVersionModel) managesVersion() bool {
	return !m.Channel.IsNull() || !m.Follow.IsNull() || !m.Pinned.IsNull() || !m.UpdateMode.IsNull()
}

// biomeInstallVersionAttributes are the schema attributes of biomeInstallVersionModel.
func biomeInstallVersionAttributes() map[string]schema.Attribute {
	const person = " These need `api_base_url` and a person's own token (the signed-in user's, never a service principal's)."
	const manages = " Stating it makes Terraform the one that manages it: a change made elsewhere shows as drift and " +
		"the next apply puts the configured value back. Unset, Terraform neither reads nor writes it, and removing it " +
		"leaves the installation as it is."
	owedFixPart := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Required: true, Description: description}
	}
	return map[string]schema.Attribute{
		"channel": schema.StringAttribute{
			Optional: true,
			Description: "Release channel the installation follows. Written when the configuration changes, and cleared " +
				"(back to the declared channel) when the attribute is removed. It is never read back: a channel a person " +
				"chooses afterwards stands, with no drift." + person,
		},
		"declared_channel": schema.StringAttribute{
			Computed: true,
			Description: "Channel the organization's applied declaration states for this installation, when one does. " +
				"Read only when a version attribute is set; a warning says when it differs from `channel`.",
		},
		"follow": schema.BoolAttribute{
			Optional:    true,
			Description: "Whether the installation follows its channel." + manages + person,
		},
		"pinned": schema.BoolAttribute{
			Optional: true,
			Description: "Whether the installation is frozen at a release. `false` unpins it. A pinned installation " +
				"does not follow, so `follow = true` is refused with it." + manages + person,
		},
		"pin_digest": schema.StringAttribute{
			Optional: true,
			Computed: true,
			Description: "Bundle archive digest to pin at (`sha256:<hex>`), with `pinned = true`. Unset, the pin freezes " +
				"the release that serves and this reports its digest." + person,
		},
		"pin_owed_fix": schema.SingleNestedAttribute{
			Optional: true,
			Description: "The root fix the pin owes, with `pinned = true`. Removing it while the pin stays does not " +
				"clear the stored one; unpinning does." + person,
			Attributes: map[string]schema.Attribute{
				"ref":    owedFixPart("Reference of the root fix."),
				"owner":  owedFixPart("Who owes it."),
				"reason": owedFixPart("Why the pin stands in for it."),
			},
		},
		"update_mode": schema.StringAttribute{
			Optional:    true,
			Description: "`auto`, `ask-on-widen` or `manual`." + manages + person,
			Validators:  []validator.String{stringOneOfValidator{allowed: biomeInstallUpdateModes}},
		},
	}
}

func (r *biomeInstallResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config biomeInstallModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || config.Pinned.IsUnknown() {
		return
	}
	if config.Pinned.ValueBool() {
		if config.Follow.ValueBool() {
			resp.Diagnostics.AddAttributeError(path.Root("follow"), "Pinned install cannot follow",
				"`follow = true` and `pinned = true` contradict each other: remove one.")
		}
		return
	}
	for name, unset := range map[string]bool{"pin_digest": config.PinDigest.IsNull(), "pin_owed_fix": config.PinOwedFix.IsNull()} {
		if !unset {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Pin detail without a pin",
				fmt.Sprintf("`%s` needs `pinned = true`.", name))
		}
	}
}

// ModifyPlan plans an unstated pin_digest: the held pin's while it stays, the
// server's answer for a new pin, and nothing without a pin.
func (r *biomeInstallResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var config, plan biomeInstallModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !config.PinDigest.IsNull() {
		return
	}
	state := biomeInstallModel{biomeInstallVersionModel: unmanagedVersion()}
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	digest := types.StringNull()
	switch {
	case plan.Pinned.IsUnknown():
		digest = types.StringUnknown()
	case plan.Pinned.ValueBool() && state.Pinned.ValueBool() && !state.PinDigest.IsNull():
		digest = state.PinDigest
	case plan.Pinned.ValueBool():
		digest = types.StringUnknown()
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("pin_digest"), digest)...)
}

func owedFixOf(ctx context.Context, value types.Object, diags *diag.Diagnostics) *client.OwedFix {
	if value.IsNull() || value.IsUnknown() {
		return nil
	}
	var model struct {
		Ref    types.String `tfsdk:"ref"`
		Owner  types.String `tfsdk:"owner"`
		Reason types.String `tfsdk:"reason"`
	}
	diags.Append(value.As(ctx, &model, basetypes.ObjectAsOptions{})...)
	return &client.OwedFix{Ref: model.Ref.ValueString(), Owner: model.Owner.ValueString(), Reason: model.Reason.ValueString()}
}

func owedFixValue(fix *client.OwedFix) types.Object {
	if fix == nil {
		return types.ObjectNull(owedFixAttrTypes)
	}
	return types.ObjectValueMust(owedFixAttrTypes, map[string]attr.Value{
		"ref":    types.StringValue(fix.Ref),
		"owner":  types.StringValue(fix.Owner),
		"reason": types.StringValue(fix.Reason),
	})
}

// sameDigest reports whether two digests name one archive, with or without the `sha256:` prefix.
func sameDigest(a, b string) bool {
	return strings.TrimPrefix(a, "sha256:") == strings.TrimPrefix(b, "sha256:")
}

// versionWrite is one change the server is asked for.
type versionWrite struct {
	what string
	do   func() error
}

// versionWrites lists what takes the install from prior to plan, in the order
// the server accepts it: an unpin before a follow, and a pin, which stops a
// follow, last.
func (r *biomeInstallResource) versionWrites(ctx context.Context, id string, plan, prior biomeInstallVersionModel, diags *diag.Diagnostics) []versionWrite {
	var writes []versionWrite
	add := func(what string, do func() error) { writes = append(writes, versionWrite{what: what, do: do}) }
	changed := func(planned, held attr.Value) bool { return !planned.IsNull() && !planned.Equal(held) }

	if changed(plan.Pinned, prior.Pinned) && !plan.Pinned.ValueBool() {
		add("unpin", func() error { return r.client.UnpinInstallation(ctx, id) })
	}
	switch {
	case changed(plan.Channel, prior.Channel):
		add("set the channel", func() error { return r.client.SetInstallationChannel(ctx, id, plan.Channel.ValueString()) })
	case plan.Channel.IsNull() && !prior.Channel.IsNull():
		add("clear the channel choice", func() error {
			err := r.client.ClearInstallationChannel(ctx, id)
			if client.AsAPIError(err, client.CodeNoDeclaredChannel) != nil {
				diags.AddWarning("Channel choice kept", "No declaration states a channel for this installation, so there "+
					"is none to go back to: it stays on the channel it has. Terraform no longer manages `channel`.")
				return nil
			}
			return err
		})
	}
	if changed(plan.UpdateMode, prior.UpdateMode) {
		add("set the update mode", func() error { return r.client.SetInstallationUpdateMode(ctx, id, plan.UpdateMode.ValueString()) })
	}
	if changed(plan.Follow, prior.Follow) {
		add("set follow", func() error { return r.client.SetInstallationFollow(ctx, id, plan.Follow.ValueBool()) })
	}
	if plan.Pinned.ValueBool() {
		newDigest := !plan.PinDigest.IsNull() && !plan.PinDigest.IsUnknown() &&
			!sameDigest(plan.PinDigest.ValueString(), prior.PinDigest.ValueString())
		if !prior.Pinned.ValueBool() || newDigest || changed(plan.PinOwedFix, prior.PinOwedFix) {
			// An unknown digest is a new pin with none stated: it sends none.
			digest := optString(plan.PinDigest)
			owedFix := owedFixOf(ctx, plan.PinOwedFix, diags)
			add("pin", func() error { return r.client.PinInstallation(ctx, id, digest, owedFix) })
		}
	}
	return writes
}

// settleVersion replaces the computed values a plan left unknown when the
// server is not asked or does not answer.
func (m *biomeInstallVersionModel) settleVersion(prior biomeInstallVersionModel) {
	if m.DeclaredChannel.IsUnknown() {
		m.DeclaredChannel = prior.DeclaredChannel
		if !m.managesVersion() || prior.DeclaredChannel.IsUnknown() {
			m.DeclaredChannel = types.StringNull()
		}
	}
	if m.PinDigest.IsUnknown() {
		m.PinDigest = types.StringNull()
	}
}

// applyVersion writes the version choices that differ from prior and fills the
// computed values of plan.
func (r *biomeInstallResource) applyVersion(ctx context.Context, id string, plan *biomeInstallVersionModel, prior biomeInstallVersionModel, diags *diag.Diagnostics) {
	writes := r.versionWrites(ctx, id, *plan, prior, diags)
	if diags.HasError() {
		return
	}
	if len(writes) == 0 && !plan.managesVersion() {
		plan.settleVersion(prior)
		return
	}
	row, err := r.client.ReadInstallationVersion(ctx, id)
	if err != nil {
		addGatewayError(diags, err, "Failed to read the version control of the biome install")
		return
	}
	if len(writes) > 0 {
		if row.VersionControl == nil {
			diags.AddError("Version control is not available", "Biome Host states no `versionControl` for this "+
				"installation, so nothing was written. It states it only to a person's own token, and an older Biome "+
				"Host does not state it at all: use a signed-in user's token and a Biome Host that has it, or remove "+
				"`channel`, `follow`, `pinned` and `update_mode`.")
			return
		}
		for _, write := range writes {
			if err := write.do(); err != nil {
				addGatewayError(diags, err, "Failed to "+write.what+" of the biome install")
				return
			}
		}
		if row, err = r.client.ReadInstallationVersion(ctx, id); err != nil {
			addGatewayError(diags, err, "Failed to read the version control of the biome install")
			return
		}
	}
	vc := row.VersionControl
	if vc == nil {
		plan.settleVersion(prior)
		return
	}
	if plan.PinDigest.IsUnknown() && plan.Pinned.ValueBool() && vc.Pin != nil {
		plan.PinDigest = types.StringValue(vc.Pin.Digest)
	}
	plan.DeclaredChannel = types.StringNull()
	if plan.managesVersion() && vc.DeclaredChannel != nil {
		plan.DeclaredChannel = types.StringValue(*vc.DeclaredChannel)
	}
	plan.settleVersion(prior)
	warnDeclaredChannel(*plan, diags)
}

func warnDeclaredChannel(m biomeInstallVersionModel, diags *diag.Diagnostics) {
	if m.Channel.IsNull() || m.DeclaredChannel.IsNull() || m.Channel.Equal(m.DeclaredChannel) {
		return
	}
	diags.AddWarning("Channel differs from the declared one", fmt.Sprintf("The configuration states channel %q and "+
		"the applied declaration states %q. A choice made through `channel` or by a person wins over the declaration.",
		m.Channel.ValueString(), m.DeclaredChannel.ValueString()))
}

// readVersion refreshes what the configuration states from the server. A row
// with no `versionControl` is unknown: state is kept. `channel` is never read.
func (r *biomeInstallResource) readVersion(ctx context.Context, id string, state *biomeInstallVersionModel, diags *diag.Diagnostics) {
	if !state.managesVersion() || !r.client.HasAPIBaseURL() {
		return
	}
	row, err := r.client.ReadInstallationVersion(ctx, id)
	if err != nil {
		addGatewayError(diags, err, "Failed to read the version control of the biome install")
		return
	}
	vc := row.VersionControl
	if vc == nil {
		return
	}
	state.DeclaredChannel = types.StringPointerValue(vc.DeclaredChannel)
	if !state.Follow.IsNull() {
		state.Follow = types.BoolValue(vc.Follow == client.InstallationFollowing)
	}
	if !state.Pinned.IsNull() {
		state.Pinned = types.BoolValue(vc.Pin != nil)
		switch {
		case vc.Pin == nil:
			state.PinDigest = types.StringNull()
		case state.PinDigest.IsNull() || !sameDigest(state.PinDigest.ValueString(), vc.Pin.Digest):
			state.PinDigest = types.StringValue(vc.Pin.Digest)
		}
		if !state.PinOwedFix.IsNull() {
			state.PinOwedFix = owedFixValue(row.OwedFix)
		}
	}
	if !state.UpdateMode.IsNull() {
		state.UpdateMode = types.StringPointerValue(vc.UpdateMode)
	}
	warnDeclaredChannel(*state, diags)
}
