// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// errFromDiags collapses error-level diagnostics into a single error so a
// helper can return `error` rather than threading diagnostics through.
func errFromDiags(diags diag.Diagnostics) error {
	var msgs []string
	for _, d := range diags.Errors() {
		msgs = append(msgs, d.Summary()+": "+d.Detail())
	}
	if len(msgs) == 0 {
		return nil
	}
	out := msgs[0]
	for _, m := range msgs[1:] {
		out += "; " + m
	}
	return errors.New(out)
}

// warnRefusal reports a resource the service saved but did not put in effect.
// The apply does not fail: the resource exists and belongs in state.
func warnRefusal(diags *diag.Diagnostics, refusal *client.Refusal) {
	if refusal == nil {
		return
	}
	diags.AddWarning("Saved but refused", fmt.Sprintf("%s: %s. It is not in effect until the cause is fixed.",
		refusal.Code, strings.TrimSuffix(refusal.Message, ".")))
}

// pathOf is a tiny wrapper to build an attribute path at the provider root.
func pathOf(attr string) path.Path {
	return path.Root(attr)
}

// optString returns a pointer-safe string value, treating null/unknown as "".
func optString(v types.String) string {
	if v.IsNull() || v.IsUnknown() {
		return ""
	}
	return v.ValueString()
}

// strOrNull builds a types.String, mapping "" from the server to null so an
// optional attribute that the server omits stays null in state.
func strOrNull(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

// specString reads a string field out of a server-returned spec map.
func specString(spec map[string]any, key string) string {
	if spec == nil {
		return ""
	}
	if v, ok := spec[key].(string); ok {
		return v
	}
	return ""
}

// numberFromSpec reads a numeric field out of a server-returned spec map. JSON
// numbers decode to float64, so the float64 path is the live one; the int64
// path guards against a non-default decoder.
func numberFromSpec(spec map[string]any, key string) (float64, bool) {
	if spec == nil {
		return 0, false
	}
	switch v := spec[key].(type) {
	case float64:
		return v, true
	case int64:
		return float64(v), true
	default:
		return 0, false
	}
}

// normalizedToValue parses a jsontypes.Normalized JSON blob (object OR array)
// into a Go value for inclusion in a spec. A null/unknown/empty value yields a
// nil value so the field is omitted from the spec.
func normalizedToValue(v jsontypes.Normalized) (any, error) {
	if v.IsNull() || v.IsUnknown() || v.ValueString() == "" {
		return nil, nil
	}
	var out any
	if err := json.Unmarshal([]byte(v.ValueString()), &out); err != nil {
		return nil, fmt.Errorf("parse JSON value: %w", err)
	}
	return out, nil
}

// specNormalized serializes a server-returned spec field (object or array) into
// a jsontypes.Normalized. encoding/json sorts object keys deterministically, and
// jsontypes compares semantically, so the round-trip is drift-free. A missing or
// null field yields a normalized null.
func specNormalized(spec map[string]any, key string) jsontypes.Normalized {
	raw, ok := spec[key]
	if !ok || raw == nil {
		return jsontypes.NewNormalizedNull()
	}
	buf, err := json.Marshal(raw)
	if err != nil {
		return jsontypes.NewNormalizedNull()
	}
	return jsontypes.NewNormalizedValue(string(buf))
}

// stringList reads a []string field out of a server-returned spec map.
func stringList(spec map[string]any, key string) []string {
	raw, ok := spec[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// sameInstant reports whether two RFC 3339 strings name the same time, so the
// server's ISO form of `until` does not read as a change from the declared one.
func sameInstant(a, b string) bool {
	ta, errA := time.Parse(time.RFC3339, a)
	tb, errB := time.Parse(time.RFC3339, b)
	return errA == nil && errB == nil && ta.Equal(tb)
}

// saveCreated records a just-created object in the state before anything that
// can fail: without it a failed read after create leaves the object untracked
// and the next apply creates another. The planned values are kept, unknown ones
// as null; a successful read replaces them.
//
// Only for a create that always makes a new object (or, as xema_project does,
// records the adoption). Never where create can return or replace an existing
// object: a failed read would taint it and the next apply would delete it.
func saveCreated(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, id string, diags *diag.Diagnostics) {
	known, err := tftypes.Transform(plan.Raw, func(_ *tftypes.AttributePath, v tftypes.Value) (tftypes.Value, error) {
		if !v.IsKnown() {
			return tftypes.NewValue(v.Type(), nil), nil
		}
		return v, nil
	})
	if err != nil {
		diags.AddError("Failed to save the created "+id, err.Error())
		return
	}
	state.Raw = known
	diags.Append(state.SetAttribute(ctx, path.Root("id"), id)...)
}
