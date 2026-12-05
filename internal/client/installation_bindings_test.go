// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

type seenInstallationCall struct {
	method, path, auth, org string
	hasOrgHeader            bool
	body                    map[string]any
}

// installationServer answers every call with status and payload and records it.
func installationServer(t *testing.T, status int, payload any) (*httptest.Server, *seenInstallationCall) {
	t.Helper()
	seen := &seenInstallationCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.method, seen.path, seen.auth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		_, seen.hasOrgHeader = r.Header["X-Xema-Org-Id"]
		seen.org = r.Header.Get("X-Xema-Org-Id")
		if r.Method == http.MethodPut || r.Method == http.MethodPost {
			seen.body = nil
			_ = json.NewDecoder(r.Body).Decode(&seen.body)
		}
		w.WriteHeader(status)
		if status >= 200 && status < 300 {
			writeData(w, payload)
			return
		}
		_ = json.NewEncoder(w).Encode(payload)
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

func TestListInstallationBindings(t *testing.T) {
	srv, seen := installationServer(t, http.StatusOK, map[string]any{
		"bindings": []any{map[string]any{
			"id": "b-1", "role": "installation_owner", "subject": "user:u-1", "until": nil,
			"createdBy": "user:u-0", "createdAt": "2026-01-01T00:00:00Z", "updatedAt": "2026-01-01T00:00:00Z",
		}, map[string]any{
			"id": "b-2", "role": "installation_admin", "subject": "user:u-2", "until": "2027-01-01T00:00:00Z",
			"createdBy": "user:u-0", "createdAt": "2026-01-01T00:00:00Z", "updatedAt": "2026-01-01T00:00:00Z",
		}},
		"viewerMayDecide": true,
		"pending":         []any{}, // a later door release adds this member: it must break nothing
	})
	c := New(srv.URL, "org-123", "tok-abc", srv.Client()).WithAPIBaseURL(srv.URL + "/")
	list, err := c.ListInstallationBindings(context.Background())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if seen.method != http.MethodGet || seen.path != "/authorization-api/platform/installation-bindings" {
		t.Errorf("call = %s %s", seen.method, seen.path)
	}
	if seen.auth != "Bearer tok-abc" {
		t.Errorf("auth = %q", seen.auth)
	}
	if seen.hasOrgHeader {
		t.Errorf("an installation call must send no X-Xema-Org-Id, sent %q", seen.org)
	}
	if len(list.Bindings) != 2 || !list.ViewerMayDecide {
		t.Fatalf("list = %+v", list)
	}
	if list.Bindings[0].Until != nil || list.Bindings[0].Subject != "user:u-1" {
		t.Errorf("binding 0 = %+v", list.Bindings[0])
	}
	if u := list.Bindings[1].Until; u == nil || *u != "2027-01-01T00:00:00Z" {
		t.Errorf("binding 1 until = %v", u)
	}
}

func TestBindInstallationSendsKeyAndUntil(t *testing.T) {
	srv, seen := installationServer(t, http.StatusOK, map[string]any{
		"binding": map[string]any{"id": "b-1", "role": "installation_admin", "subject": "user:u-2", "until": "2027-01-01T00:00:00Z"},
		"written": true,
	})
	c := New(srv.URL, "org-123", "tok-abc", srv.Client()).WithAPIBaseURL(srv.URL)
	key := InstallationBindingKey{Role: "installation_admin", Subject: "user:u-2"}
	b, written, err := c.BindInstallation(context.Background(), key, "2027-01-01T00:00:00Z")
	if err != nil {
		t.Fatalf("bind: %v", err)
	}
	if !written || b.ID != "b-1" {
		t.Errorf("binding = %+v written = %v", b, written)
	}
	if seen.method != http.MethodPut || seen.path != "/authorization-api/platform/installation-bindings" {
		t.Errorf("call = %s %s", seen.method, seen.path)
	}
	if seen.hasOrgHeader {
		t.Errorf("sent X-Xema-Org-Id %q", seen.org)
	}
	if seen.body["role"] != "installation_admin" || seen.body["subject"] != "user:u-2" || seen.body["until"] != "2027-01-01T00:00:00Z" {
		t.Errorf("body = %v", seen.body)
	}

	_, _, err = c.BindInstallation(context.Background(), key, "")
	if err != nil {
		t.Fatalf("bind: %v", err)
	}
	if _, ok := seen.body["until"]; ok {
		t.Errorf("no until must send none: %v", seen.body)
	}
}

func TestBindInstallationIdempotentAnswer(t *testing.T) {
	srv, _ := installationServer(t, http.StatusOK, map[string]any{
		"binding": map[string]any{"id": "b-1", "role": "installation_owner", "subject": "user:u-1"},
		"written": false,
	})
	c := New(srv.URL, "", "tok", srv.Client()).WithAPIBaseURL(srv.URL)
	_, written, err := c.BindInstallation(context.Background(), InstallationBindingKey{Role: "installation_owner", Subject: "user:u-1"}, "")
	if err != nil || written {
		t.Fatalf("written = %v, err = %v", written, err)
	}
}

func TestUnbindInstallation(t *testing.T) {
	srv, seen := installationServer(t, http.StatusOK, map[string]any{
		"binding": map[string]any{"id": "b-1", "role": "installation_owner", "subject": "user:u-1"},
		"ended":   true,
	})
	c := New(srv.URL, "org-123", "tok", srv.Client()).WithAPIBaseURL(srv.URL)
	b, ended, err := c.UnbindInstallation(context.Background(), InstallationBindingKey{Role: "installation_owner", Subject: "user:u-1"})
	if err != nil || !ended || b == nil || b.ID != "b-1" {
		t.Fatalf("binding = %+v ended = %v err = %v", b, ended, err)
	}
	if seen.method != http.MethodPost || seen.path != "/authorization-api/platform/installation-bindings/unbind" {
		t.Errorf("call = %s %s", seen.method, seen.path)
	}
	if seen.hasOrgHeader {
		t.Errorf("sent X-Xema-Org-Id %q", seen.org)
	}
	if len(seen.body) != 2 || seen.body["role"] != "installation_owner" || seen.body["subject"] != "user:u-1" {
		t.Errorf("body = %v", seen.body)
	}
}

func TestUnbindInstallationNothingLive(t *testing.T) {
	srv, _ := installationServer(t, http.StatusOK, map[string]any{"binding": nil, "ended": false})
	c := New(srv.URL, "", "tok", srv.Client()).WithAPIBaseURL(srv.URL)
	b, ended, err := c.UnbindInstallation(context.Background(), InstallationBindingKey{Role: "installation_admin", Subject: "user:x"})
	if err != nil || ended || b != nil {
		t.Fatalf("binding = %+v ended = %v err = %v", b, ended, err)
	}
}

func TestInstallationBindingRefusalCodeIsDecoded(t *testing.T) {
	srv, _ := installationServer(t, http.StatusConflict, map[string]any{
		"code": CodeInstallationLastOwner, "detail": "the last durable Installation Owner cannot be unbound",
	})
	c := New(srv.URL, "", "tok", srv.Client()).WithAPIBaseURL(srv.URL)
	_, _, err := c.UnbindInstallation(context.Background(), InstallationBindingKey{Role: "installation_owner", Subject: "user:u-1"})
	apiErr := AsAPIError(err, CodeInstallationLastOwner)
	if apiErr == nil {
		t.Fatalf("err = %v, want code %s", err, CodeInstallationLastOwner)
	}
	if apiErr.Status != http.StatusConflict || apiErr.Service != "authorization-api" || apiErr.Text() == "" {
		t.Errorf("apiErr = %+v", apiErr)
	}
}

func TestInstallationCallNeedsNoOrg(t *testing.T) {
	srv, _ := installationServer(t, http.StatusOK, map[string]any{"bindings": []any{}, "viewerMayDecide": false})
	c := NewOrgPending(srv.URL, "tok", srv.Client()).WithAPIBaseURL(srv.URL)
	if _, err := c.ListInstallationBindings(context.Background()); err != nil {
		t.Fatalf("an org-pending client must still reach the installation door: %v", err)
	}
}

func TestInstallationCallNeedsTheAPIBaseURL(t *testing.T) {
	c := New("http://control-plane.invalid", "", "tok", nil)
	if _, err := c.ListInstallationBindings(context.Background()); err == nil {
		t.Fatal("a missing api_base_url must be an error")
	}
}

func TestInstallationBindingKeyBody(t *testing.T) {
	b := InstallationBindingKey{Role: "installation_owner", Subject: "user:u-1"}.body()
	if len(b) != 2 || b["role"] != "installation_owner" || b["subject"] != "user:u-1" {
		t.Errorf("body = %v", b)
	}
}
