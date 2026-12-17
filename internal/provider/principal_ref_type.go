// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// storedServicePrincipalPrefix is the door's stored spelling of a service principal ref.
const storedServicePrincipalPrefix = "service-principal:"

// canonicalPrincipalRef is the door's stored spelling of ref: `service:<uuid>` is accepted but stored as
// `service-principal:<uuid>`; every other ref is its own spelling.
//
// @deprecated the door accepts and rewrites the legacy `service:<uuid>` spelling; this canonicalisation retires
// with it, in a provider major, once the door refuses `service:<uuid>`.
func canonicalPrincipalRef(ref string) string {
	if workloadServiceUUIDRef.MatchString(ref) {
		return storedServicePrincipalPrefix + strings.TrimPrefix(ref, "service:")
	}
	return ref
}

// principalRefType is the string type of a binding's principal ref. Its values are semantically equal when the
// door stores them alike, so the two spellings of one service principal are no diff and no replacement.
type principalRefType struct {
	basetypes.StringType
}

var _ basetypes.StringTypable = principalRefType{}

func (t principalRefType) Equal(o attr.Type) bool {
	other, ok := o.(principalRefType)
	return ok && t.StringType.Equal(other.StringType)
}

func (t principalRefType) String() string { return "principalRefType" }

func (t principalRefType) ValueFromString(_ context.Context, in basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return principalRefValue{StringValue: in}, nil
}

func (t principalRefType) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	v, err := t.StringType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}
	s, ok := v.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type %T", v)
	}
	return principalRefValue{StringValue: s}, nil
}

func (t principalRefType) ValueType(context.Context) attr.Value { return principalRefValue{} }

// principalRefValue is a principal ref compared by the door's stored spelling.
type principalRefValue struct {
	basetypes.StringValue
}

var _ basetypes.StringValuableWithSemanticEquals = principalRefValue{}

func newPrincipalRef(ref string) principalRefValue {
	return principalRefValue{StringValue: basetypes.NewStringValue(ref)}
}

func (v principalRefValue) Type(context.Context) attr.Type { return principalRefType{} }

func (v principalRefValue) Equal(o attr.Value) bool {
	other, ok := o.(principalRefValue)
	return ok && v.StringValue.Equal(other.StringValue)
}

func (v principalRefValue) StringSemanticEquals(_ context.Context, o basetypes.StringValuable) (bool, diag.Diagnostics) {
	other, ok := o.(principalRefValue)
	if !ok {
		var diags diag.Diagnostics
		diags.AddError("Semantic equality check error", fmt.Sprintf("expected a principalRefValue, got %T", o))
		return false, diags
	}
	if v.IsNull() || v.IsUnknown() || other.IsNull() || other.IsUnknown() {
		return v.StringValue.Equal(other.StringValue), nil
	}
	return canonicalPrincipalRef(v.ValueString()) == canonicalPrincipalRef(other.ValueString()), nil
}

// samePrincipalRef reports whether two principals of one kind hold the same stored ref. The door rewrites
// `service:<uuid>` only for a subject, so only a subject's ref is canonicalised. The ref type's own semantic
// equality cannot see the kind and canonicalises for every kind; it applies to refresh only, and a replace is
// decided here.
func samePrincipalRef(a, b authorizationBindingPrincipalModel) bool {
	if a.Kind.ValueString() == "subject" {
		return canonicalPrincipalRef(a.Ref.ValueString()) == canonicalPrincipalRef(b.Ref.ValueString())
	}
	return a.Ref.ValueString() == b.Ref.ValueString()
}
