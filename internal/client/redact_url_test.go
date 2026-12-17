// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"strings"
	"testing"
)

func TestRequireHTTPSInvalidURLDoesNotEchoPassword(t *testing.T) {
	for _, raw := range []string{"user:s3cr3tpw@", "//user:s3cr3tpw@", "http://%zz:s3cr3tpw@host", "user:s3cr3tpw@host/path", "client:secret"} {
		err := requireHTTPS("token_endpoint", raw)
		if err == nil {
			t.Fatalf("%q must be refused", raw)
		}
		if strings.Contains(err.Error(), "s3cr3tpw") || strings.Contains(err.Error(), "client:secret") {
			t.Errorf("%q: error leaks the password: %v", raw, err)
		}
	}
}
