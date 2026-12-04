// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// federatedIssuerScheme is the scheme an OIDC issuer starts with.
const federatedIssuerScheme = "https://"

// federatedForbiddenRunes are the wildcard and glob characters a federated
// issuer or subject never holds: both are matched byte for byte.
const federatedForbiddenRunes = "*?[]{}"

// exactValueValidator mirrors the service's exactness rule so a refusal shows at
// plan time: the value is non-empty, has no leading or trailing whitespace, and
// holds no control character or wildcard character. The service stays the
// authority and judges the value again.
type exactValueValidator struct {
	// scheme, when set, is the prefix the value must start with.
	scheme string
}

func (v exactValueValidator) Description(context.Context) string {
	text := "must be exact: non-empty, no leading or trailing whitespace, no control characters and none of " +
		federatedForbiddenRunes
	if v.scheme != "" {
		text += "; must start with " + v.scheme
	}
	return text
}

func (v exactValueValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v exactValueValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	fail := func(reason string) {
		resp.Diagnostics.AddAttributeError(req.Path, "Value is not exact",
			fmt.Sprintf("%s %s; got %q.", req.Path, reason, value))
	}
	switch {
	case value == "":
		fail("must not be empty")
	case strings.TrimSpace(value) != value:
		fail("must not have leading or trailing whitespace")
	case strings.ContainsFunc(value, unicode.IsControl):
		fail("must not contain control characters")
	case strings.ContainsAny(value, federatedForbiddenRunes):
		fail("is matched exactly and must not contain any of " + federatedForbiddenRunes)
	case v.scheme != "" && !strings.HasPrefix(value, v.scheme):
		fail("must start with " + v.scheme)
	}
}
