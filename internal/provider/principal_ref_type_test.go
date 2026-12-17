// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
)

func TestPrincipalRefSemanticEquality(t *testing.T) {
	const id = "0b6f7f3e-5a0c-4a53-9f55-1f0c2f6d9a11"
	const other = "1c7a8a4f-6b1d-4b64-8a66-2a1d3a7e0b22"
	cases := []struct {
		name string
		a, b string
		want bool
	}{
		{"service vs stored", "service:" + id, "service-principal:" + id, true},
		{"stored vs service", "service-principal:" + id, "service:" + id, true},
		{"same spelling", "service:" + id, "service:" + id, true},
		{"different uuids", "service:" + id, "service-principal:" + other, false},
		{"other ref", "team-1", "team-2", false},
		{"workload name is not rewritten", "service:billing", "service-principal:billing", false},
		{"other ref vs service", "team-1", "service:" + id, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, diags := newPrincipalRef(c.a).StringSemanticEquals(context.Background(), newPrincipalRef(c.b))
			if diags.HasError() {
				t.Fatalf("diags: %v", diags)
			}
			if got != c.want {
				t.Errorf("semantic equality of %q and %q = %v, want %v", c.a, c.b, got, c.want)
			}
		})
	}
}

func TestAuthorizationBindingPrincipalRefUsesTheSemanticType(t *testing.T) {
	sch, _ := bindingSchema(t, &authorizationBindingResource{})
	principal := sch.Attributes["principal"].(schema.SingleNestedAttribute)
	ref := principal.Attributes["ref"].(schema.StringAttribute)
	if _, ok := ref.CustomType.(principalRefType); !ok {
		t.Errorf("principal.ref must use principalRefType, got %T", ref.CustomType)
	}
	if len(principal.PlanModifiers) == 0 {
		t.Error("a real principal change must still replace the binding")
	}
}
