// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCreateSendsAuthAndOrgHeaders(t *testing.T) {
	var gotAuth, gotOrg, gotPath, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotOrg = r.Header.Get("X-Xema-Org-Id")
		gotPath = r.URL.Path
		gotMethod = r.Method
		writeData(w, Handle{Kind: "project", PhysicalID: "p-1", ManagedKey: "demo"})
	}))
	defer srv.Close()

	c := New(srv.URL+"/", "org-123", "tok-abc", srv.Client())
	h, err := c.Create(context.Background(), "project", map[string]any{"name": "demo"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if h.PhysicalID != "p-1" {
		t.Errorf("physical id = %q, want p-1", h.PhysicalID)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("method = %q, want POST", gotMethod)
	}
	if gotPath != "/control-plane/resources/project" {
		t.Errorf("path = %q", gotPath)
	}
	if gotAuth != "Bearer tok-abc" {
		t.Errorf("auth header = %q", gotAuth)
	}
	if gotOrg != "org-123" {
		t.Errorf("org header = %q", gotOrg)
	}
}

func TestNotWiredKindSurfacesAsAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotImplemented)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"code":    "RESOURCE_KIND_NOT_WIRED",
			"message": "kind 'skill' is not wired",
		})
	}))
	defer srv.Close()

	c := New(srv.URL, "org-1", "tok", srv.Client())
	_, err := c.Create(context.Background(), "skill", map[string]any{})
	if err == nil {
		t.Fatal("expected error for not-wired kind")
	}
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T", err)
	}
	if apiErr.Status != http.StatusNotImplemented {
		t.Errorf("status = %d, want 501", apiErr.Status)
	}
	if apiErr.Code != "RESOURCE_KIND_NOT_WIRED" {
		t.Errorf("code = %q", apiErr.Code)
	}
}

func TestReadNotFoundDetected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := New(srv.URL, "org-1", "tok", srv.Client())
	_, err := c.Read(context.Background(), "project", "missing")
	if !IsNotFound(err) {
		t.Fatalf("expected IsNotFound, got %v", err)
	}
}

func TestInstallationOrgMethodsUseInstallationPaths(t *testing.T) {
	type call struct{ method, path, org, auth string }
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		org := r.Header.Get("X-Xema-Org-Id")
		calls = append(calls, call{r.Method, r.URL.Path, org, r.Header.Get("Authorization")})
		switch r.Method {
		case http.MethodPost:
			writeData(w, Handle{Kind: "org", PhysicalID: "o-1", ManagedKey: "acme"})
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			writeData(w, Resource{Kind: "org", PhysicalID: "o-1"})
		}
	}))
	defer srv.Close()

	c := New(srv.URL, "org-123", "tok-pa", srv.Client())
	ctx := context.Background()
	if _, err := c.CreateInstallationOrg(ctx, map[string]any{"name": "acme"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ReadInstallationOrg(ctx, "o-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.UpdateInstallationOrg(ctx, "o-1", map[string]any{"name": "acme"}); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteInstallationOrg(ctx, "o-1"); err != nil {
		t.Fatal(err)
	}

	want := []call{
		{http.MethodPost, "/control-plane/installation/orgs", "org-123", "Bearer tok-pa"},
		{http.MethodGet, "/control-plane/installation/orgs/o-1", "org-123", "Bearer tok-pa"},
		{http.MethodPut, "/control-plane/installation/orgs/o-1", "org-123", "Bearer tok-pa"},
		{http.MethodDelete, "/control-plane/installation/orgs/o-1", "org-123", "Bearer tok-pa"},
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %v", calls)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Errorf("call %d = %+v, want %+v", i, calls[i], want[i])
		}
	}
}

func TestOrgScopedCallsStillSendOrgHeader(t *testing.T) {
	var gotOrg, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotOrg = r.Header.Get("X-Xema-Org-Id")
		gotPath = r.URL.Path
		writeData(w, Resource{Kind: "org", PhysicalID: "o-1"})
	}))
	defer srv.Close()

	c := New(srv.URL, "org-123", "tok", srv.Client())
	if _, err := c.Read(context.Background(), "org", "o-1"); err != nil {
		t.Fatal(err)
	}
	if gotOrg != "org-123" || gotPath != "/control-plane/resources/org/o-1" {
		t.Errorf("org=%q path=%q", gotOrg, gotPath)
	}
}

// writeData answers as control-plane-api does: the payload under {"data": ...}.
func writeData(w http.ResponseWriter, payload any) {
	_ = json.NewEncoder(w).Encode(map[string]any{"data": payload})
}

func TestBareBodyIsRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(Resource{Kind: "org", PhysicalID: "o-1"})
	}))
	defer srv.Close()

	c := New(srv.URL, "org-1", "tok", srv.Client())
	if _, err := c.Read(context.Background(), "org", "o-1"); err == nil {
		t.Fatal("a body without the data envelope must be an error, not empty fields")
	}
}

func TestListUnwrapsTheDataArray(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeData(w, []Resource{{Kind: "project", PhysicalID: "p-1", ManagedKey: "demo"}})
	}))
	defer srv.Close()

	c := New(srv.URL, "org-1", "tok", srv.Client())
	got, err := c.ListByManagedKey(context.Background(), "project", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].PhysicalID != "p-1" {
		t.Fatalf("list = %+v", got)
	}
}

func TestCreateDecodesOneTimeOutputs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeData(w, map[string]any{
			"kind": "service-principal", "physicalId": "sp-1", "managedKey": "ci",
			"oneTimeOutputs": map[string]string{
				"clientId": "cid", "clientSecret": "s3cret", "tokenEndpoint": "https://t/token", "credentialRevision": "1",
			},
		})
	}))
	defer srv.Close()

	c := New(srv.URL, "org-1", "tok", srv.Client())
	h, err := c.Create(context.Background(), "service-principal", map[string]any{"name": "ci"})
	if err != nil {
		t.Fatal(err)
	}
	if h.OneTimeOutputs["clientSecret"] != "s3cret" || h.OneTimeOutputs["clientId"] != "cid" ||
		h.OneTimeOutputs["tokenEndpoint"] != "https://t/token" || h.OneTimeOutputs["credentialRevision"] != "1" {
		t.Fatalf("one-time outputs = %#v", h.OneTimeOutputs)
	}
}

func TestRotateServicePrincipalCredential(t *testing.T) {
	var gotMethod, gotPath, gotKey, gotOrg, gotAuth string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		gotKey = r.Header.Get("Idempotency-Key")
		gotOrg = r.Header.Get("X-Xema-Org-Id")
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		writeData(w, map[string]any{
			"credentialRevision": 2, "clientId": "cid", "tokenEndpoint": "https://t/token",
			"clientSecret": "new-secret", "replayed": false,
		})
	}))
	defer srv.Close()

	c := New(srv.URL, "org-1", "tok", srv.Client())
	got, err := c.RotateServicePrincipalCredential(context.Background(), "sp-1", 300, "key-1")
	if err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotPath != "/control-plane/resources/service-principal/sp-1/credential-rotations" {
		t.Errorf("request = %s %s", gotMethod, gotPath)
	}
	if gotKey != "key-1" || gotOrg != "org-1" || gotAuth != "Bearer tok" {
		t.Errorf("headers: key=%q org=%q auth=%q", gotKey, gotOrg, gotAuth)
	}
	if gotBody["overlapSeconds"] != float64(300) {
		t.Errorf("body = %#v", gotBody)
	}
	if got.ClientSecret != "new-secret" || got.CredentialRevision != 2 || got.ClientID != "cid" ||
		got.TokenEndpoint != "https://t/token" || got.Replayed {
		t.Errorf("rotated = %+v", got)
	}
}

func TestRotateServicePrincipalCredentialSurfacesTypedError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]string{"code": "SERVICE_PRINCIPAL_SECRET_NOT_DELIVERED", "message": "replayed"})
	}))
	defer srv.Close()

	c := New(srv.URL, "org-1", "tok", srv.Client())
	_, err := c.RotateServicePrincipalCredential(context.Background(), "sp-1", 300, "key-1")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "SERVICE_PRINCIPAL_SECRET_NOT_DELIVERED" {
		t.Fatalf("err = %v", err)
	}
}

func TestAPIErrorEchoesBodyWhenMessageEmpty(t *testing.T) {
	e := &APIError{Status: 422, Code: "VALIDATION_FAILED", body: `{"code":"VALIDATION_FAILED","detail":"bad actions"}`}
	if got := e.Error(); !strings.Contains(got, "VALIDATION_FAILED") || !strings.Contains(got, `"detail":"bad actions"`) {
		t.Errorf("error = %q, want code and raw body", got)
	}
	long := &APIError{Status: 422, Code: "X", body: strings.Repeat("a", 2000)}
	if got := long.Error(); len(got) > 600 {
		t.Errorf("error length = %d, want the body bounded", len(got))
	}
	withMessage := &APIError{Status: 422, Code: "X", Message: "no good", body: "raw"}
	if got := withMessage.Error(); strings.Contains(got, "raw") || !strings.Contains(got, "no good") {
		t.Errorf("error = %q, want the message and not the body", got)
	}
}

func TestProblemDocumentRefusalNamesDetailAndDenyCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":     "about:blank",
			"title":    "Forbidden",
			"status":   403,
			"code":     "FORBIDDEN",
			"detail":   "the caller holds no grant on this space",
			"denyCode": "NO_GRANT",
		})
	}))
	defer srv.Close()

	c := New(srv.URL, "org-1", "tok", srv.Client())
	_, err := c.Create(context.Background(), "skill", map[string]any{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %v", err)
	}
	want := "the caller holds no grant on this space (denyCode NO_GRANT)"
	if got := apiErr.Text(); got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
	if got := apiErr.Error(); !strings.Contains(got, "FORBIDDEN "+want) {
		t.Errorf("error = %q, want code, detail and deny code", got)
	}
	titleOnly := &APIError{Status: 403, Code: "FORBIDDEN", Title: "Forbidden"}
	if got := titleOnly.Text(); got != "Forbidden" {
		t.Errorf("title fallback = %q", got)
	}
}

func TestAPIErrorNamesTheService(t *testing.T) {
	cp := &APIError{Status: 404, Code: "X", Message: "m"}
	if got := cp.Error(); got != "control-plane responded 404: X m" {
		t.Errorf("control plane: %q", got)
	}
	svc := &APIError{Status: 403, Code: "Y", Message: "n", Service: "biome-host-api"}
	if got := svc.Error(); got != "biome-host-api responded 403: Y n" {
		t.Errorf("service: %q", got)
	}
}

func TestHandleUnmarshalsOrgOwnerOutcome(t *testing.T) {
	var h Handle
	raw := `{"kind":"org","physicalId":"o-1","managedKey":"acme","owner":{"outcome":"invited","delivery":{"outcome":"NOT_SENT","reason":"mail_disabled"}}}`
	if err := json.Unmarshal([]byte(raw), &h); err != nil {
		t.Fatal(err)
	}
	if h.Owner == nil || h.Owner.Outcome != "invited" || h.Owner.Delivery == nil || h.Owner.Delivery.Outcome != "NOT_SENT" || h.Owner.Delivery.Reason != "mail_disabled" {
		t.Fatalf("owner = %+v", h.Owner)
	}
	var bare Handle
	if err := json.Unmarshal([]byte(`{"kind":"org","physicalId":"o-1"}`), &bare); err != nil || bare.Owner != nil {
		t.Fatalf("absent owner must stay nil: %v %+v", err, bare.Owner)
	}
}

// asyncServer answers 202 pending n times, then final; it records every request.
type asyncServer struct {
	*httptest.Server
	mu                    sync.Mutex
	keys, prefers, bodies []string
	// first is closed when the first request arrives.
	first chan struct{}
}

func newAsyncServer(t *testing.T, pending int, retryAfter string, final func(http.ResponseWriter)) *asyncServer {
	t.Helper()
	a := &asyncServer{first: make(chan struct{})}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		a.mu.Lock()
		a.keys = append(a.keys, r.Header.Get("Idempotency-Key"))
		a.prefers = append(a.prefers, r.Header.Get("Prefer"))
		a.bodies = append(a.bodies, string(b))
		n := len(a.keys)
		if n == 1 {
			close(a.first)
		}
		a.mu.Unlock()
		if n <= pending {
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.WriteHeader(http.StatusAccepted)
			writeData(w, map[string]any{"state": "pending", "operationId": "op-1", "stage": "running"})
			return
		}
		final(w)
	}))
	t.Cleanup(a.Close)
	return a
}

func (a *asyncServer) assertSameRequest(t *testing.T, n int) {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.keys) != n {
		t.Fatalf("requests = %d, want %d", len(a.keys), n)
	}
	for i := range a.keys {
		if a.keys[i] != "key-1" || a.prefers[i] != "respond-async" || a.bodies[i] != a.bodies[0] {
			t.Errorf("request %d: key %q prefer %q body %q; every re-send must be identical", i, a.keys[i], a.prefers[i], a.bodies[i])
		}
	}
}

func TestCreateAsyncFollowsPendingToCreated(t *testing.T) {
	a := newAsyncServer(t, 2, "0", func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusCreated)
		writeData(w, Handle{Kind: "biome-install", PhysicalID: "inst-1"})
	})
	c := New(a.URL, "org-1", "tok", a.Client())
	h, err := c.CreateAsync(context.Background(), "biome-install", map[string]any{"biomeId": "b"}, "key-1")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if h.PhysicalID != "inst-1" {
		t.Errorf("physical id = %q", h.PhysicalID)
	}
	a.assertSameRequest(t, 3)
}

func TestCreateAsyncPendingThenRefusalIsTheTypedError(t *testing.T) {
	a := newAsyncServer(t, 1, "0", func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"code":"CONTROL_PLANE_BIOME_INSTALL_CONSENT_REFUSED"}`))
	})
	c := New(a.URL, "org-1", "tok", a.Client())
	_, err := c.CreateAsync(context.Background(), "biome-install", map[string]any{}, "key-1")
	if apiErr := AsAPIError(err, "CONTROL_PLANE_BIOME_INSTALL_CONSENT_REFUSED"); apiErr == nil || apiErr.Status != 422 {
		t.Fatalf("want the 422 typed refusal, got %v", err)
	}
	a.assertSameRequest(t, 2)
}

func TestCreateAsyncPendingThenTransient503(t *testing.T) {
	a := newAsyncServer(t, 1, "0", func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"code":"TRANSIENT"}`))
	})
	c := New(a.URL, "org-1", "tok", a.Client())
	_, err := c.CreateAsync(context.Background(), "biome-install", map[string]any{}, "key-1")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 503 {
		t.Fatalf("want the 503 APIError, got %v", err)
	}
	a.assertSameRequest(t, 2)
}

func TestDeleteAsyncFollowsPendingToDone(t *testing.T) {
	a := newAsyncServer(t, 1, "0", func(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) })
	c := New(a.URL, "org-1", "tok", a.Client())
	if err := c.DeleteAsync(context.Background(), "biome-install", "inst-1", "key-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	a.assertSameRequest(t, 2)
}

func TestCreateAsyncCancelDuringTheWaitEndsTheLoop(t *testing.T) {
	a := newAsyncServer(t, 100, "3600", nil)
	c := New(a.URL, "org-1", "tok", a.Client())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.CreateAsync(ctx, "biome-install", map[string]any{}, "key-1")
		done <- err
	}()
	// The first request arrived, so the client is answering it or already waiting
	// the hour out; cancel ends the loop either way.
	<-a.first
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	a.assertSameRequest(t, 1)
}

func TestCreateAsyncHonoursRetryAfter(t *testing.T) {
	a := newAsyncServer(t, 1, "1", func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusCreated)
		writeData(w, Handle{PhysicalID: "inst-1"})
	})
	c := New(a.URL, "org-1", "tok", a.Client())
	start := time.Now()
	if _, err := c.CreateAsync(context.Background(), "biome-install", map[string]any{}, "key-1"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if got := time.Since(start); got < time.Second {
		t.Errorf("re-sent after %v, want at least the 1s Retry-After", got)
	}
}

func TestSynchronousCreateDoesNotOptIn(t *testing.T) {
	a := newAsyncServer(t, 0, "", func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusCreated)
		writeData(w, Handle{PhysicalID: "p-1"})
	})
	c := New(a.URL, "org-1", "tok", a.Client())
	if _, err := c.Create(context.Background(), "project", map[string]any{}); err != nil {
		t.Fatalf("create: %v", err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.prefers[0] != "" || a.keys[0] != "" {
		t.Errorf("a synchronous Create must not opt in: prefer %q key %q", a.prefers[0], a.keys[0])
	}
}

// A delete the control plane answers 204 (its documented answer), 200 with no
// body, or 200 with an envelope is a success; a 404 is the resource already
// gone, which IsNotFound reports so every resource's Delete treats it as done.
func TestDeleteSucceedsOnEmptyAndEnvelopeAnswers(t *testing.T) {
	cases := map[string]func(w http.ResponseWriter){
		"204 no body":   func(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) },
		"200 no body":   func(w http.ResponseWriter) { w.WriteHeader(http.StatusOK) },
		"200 data null": func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"data":null}`)) },
	}
	for name, answer := range cases {
		t.Run(name, func(t *testing.T) {
			var gotMethod, gotPath string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod, gotPath = r.Method, r.URL.Path
				answer(w)
			}))
			defer srv.Close()
			c := New(srv.URL, "org-123", "tok", srv.Client())
			if err := c.Delete(context.Background(), "team", "t-1"); err != nil {
				t.Fatalf("delete: %v", err)
			}
			if gotMethod != http.MethodDelete || gotPath != "/control-plane/resources/team/t-1" {
				t.Errorf("request = %s %s", gotMethod, gotPath)
			}
		})
	}
}

func TestDeleteNotFoundIsReportedAsNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	c := New(srv.URL, "org-123", "tok", srv.Client())
	err := c.Delete(context.Background(), "team", "t-1")
	if !IsNotFound(err) {
		t.Fatalf("err = %v, want a not-found", err)
	}
	if !IsNotFound(fmt.Errorf("wrapped: %w", err)) {
		t.Errorf("a wrapped 404 must still be a not-found")
	}
}

func TestCreateAndUpdateDecodeARefusal(t *testing.T) {
	refused := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		answer := map[string]any{"kind": "agent", "physicalId": "a-1", "managedKey": "demo"}
		if refused {
			answer["refusal"] = map[string]any{"code": "AGENT_REFUSED", "message": "no model resolves"}
		}
		writeData(w, answer)
	}))
	defer srv.Close()

	c := New(srv.URL, "org-1", "tok", srv.Client())
	ctx := context.Background()
	want := Refusal{Code: "AGENT_REFUSED", Message: "no model resolves"}

	h, err := c.Create(ctx, "agent", map[string]any{})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if h.Refusal == nil || *h.Refusal != want {
		t.Errorf("create refusal = %+v, want %+v", h.Refusal, want)
	}
	res, err := c.Update(ctx, "agent", "a-1", map[string]any{})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if res.Refusal == nil || *res.Refusal != want {
		t.Errorf("update refusal = %+v, want %+v", res.Refusal, want)
	}

	refused = false
	h, err = c.Create(ctx, "agent", map[string]any{})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	res, err = c.Update(ctx, "agent", "a-1", map[string]any{})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if h.Refusal != nil || res.Refusal != nil {
		t.Errorf("an answer without a refusal decodes nil, got %+v and %+v", h.Refusal, res.Refusal)
	}
}
