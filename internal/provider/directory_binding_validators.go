// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// stringNonEmptyValidator refuses "" at plan time: the provider sends an empty
// string as absent and reads it back null, which Terraform reports as an
// inconsistent result. Leave the attribute out instead.
type stringNonEmptyValidator struct{}

func (stringNonEmptyValidator) Description(context.Context) string {
	return "string must have at least 1 character; omit the attribute to leave it unset"
}

func (v stringNonEmptyValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (stringNonEmptyValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if req.ConfigValue.ValueString() == "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Empty string",
			"The value must have at least 1 character; omit the attribute to leave it unset.")
	}
}

// stringRefPartValidator refuses, at plan time, a biome or role part that is
// empty or contains ':' (the two parts are joined as `<biome>:<role>`). The
// role-name grammar and uniqueness stay with identity-api.
type stringRefPartValidator struct{}

func (stringRefPartValidator) Description(context.Context) string {
	return "string must be non-empty and must not contain ':'"
}

func (v stringRefPartValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (stringRefPartValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	got := req.ConfigValue.ValueString()
	if got == "" || strings.Contains(got, ":") {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value",
			fmt.Sprintf("The value must be non-empty and must not contain ':'; got %q.", got))
	}
}

// memberClaimSourcesValidator refuses at plan time the source sets identity-api
// refuses at apply with DIRECTORY_SOURCES_INVALID: a repeated source id, a
// repeated claim value, a GROUP source with a value, an APP_ROLE source without
// one, and org_role set on some sources but not all. The claim value of a GROUP
// source is its id. It checks nothing while the kind or any source field is
// unknown.
type memberClaimSourcesValidator struct{}

func (memberClaimSourcesValidator) Description(context.Context) string {
	return "sources must satisfy identity-api's rules: unique ids and claim values, no value on a GROUP source, a value on every APP_ROLE source, org_role on every source or none"
}

func (v memberClaimSourcesValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (memberClaimSourcesValidator) ValidateObject(_ context.Context, req validator.ObjectRequest, resp *validator.ObjectResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	attrs := req.ConfigValue.Attributes()
	kind, _ := attrs["kind"].(types.String)
	set, _ := attrs["sources"].(types.Set)
	if kind.IsNull() || kind.IsUnknown() || set.IsNull() || set.IsUnknown() {
		return
	}

	type source struct{ id, value, orgRole types.String }
	sources := make([]source, 0, len(set.Elements()))
	for _, e := range set.Elements() {
		obj, ok := e.(types.Object)
		if !ok || obj.IsNull() || obj.IsUnknown() {
			return
		}
		a := obj.Attributes()
		s := source{}
		s.id, _ = a["id"].(types.String)
		s.value, _ = a["value"].(types.String)
		s.orgRole, _ = a["org_role"].(types.String)
		if s.id.IsUnknown() || s.value.IsUnknown() || s.orgRole.IsUnknown() {
			return
		}
		sources = append(sources, s)
	}

	refuse := func(detail string) {
		resp.Diagnostics.AddAttributeError(req.Path.AtName("sources"), "Invalid directory sources", detail)
	}
	ids := map[string]bool{}
	claimValues := map[string]bool{}
	withRole := 0
	for _, s := range sources {
		id := s.id.ValueString()
		claimValue := id
		switch {
		case kind.ValueString() == "GROUP" && s.id.IsNull():
			refuse("A GROUP source names its object id.")
			continue
		case kind.ValueString() == "GROUP" && !s.value.IsNull():
			refuse(fmt.Sprintf("A GROUP source carries its id in the token and takes no value (source %q).", id))
		case kind.ValueString() == "APP_ROLE" && s.value.IsNull():
			refuse(fmt.Sprintf("An APP_ROLE source names the app role's value its token carries (source %q).", id))
		case kind.ValueString() == "APP_ROLE" && !s.id.IsNull() && s.id.ValueString() == s.value.ValueString():
			refuse(fmt.Sprintf("an APP_ROLE id equal to its value is redundant; omit id (source %q).", id))
			claimValue = s.value.ValueString()
		case kind.ValueString() == "APP_ROLE":
			claimValue = s.value.ValueString()
			if s.id.IsNull() {
				// Without an id the role is keyed by its value.
				id = claimValue
			}
		}
		if ids[id] {
			refuse(fmt.Sprintf("A source id appears once (source %q).", id))
		}
		if claimValues[claimValue] {
			refuse(fmt.Sprintf("A claim value appears once: two sources may not carry the same value (source %q).", id))
		}
		ids[id] = true
		claimValues[claimValue] = true
		if !s.orgRole.IsNull() {
			withRole++
		}
	}
	if withRole != 0 && withRole != len(sources) {
		for _, s := range sources {
			if s.orgRole.IsNull() {
				refuse(fmt.Sprintf("org_role is set on every source or on none (source %q has none).", s.id.ValueString()))
			}
		}
	}
}
