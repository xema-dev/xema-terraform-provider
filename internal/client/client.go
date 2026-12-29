// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

// Package client is a thin HTTP client for the Xema control-plane-api
// per-resource REST surface that the Terraform provider binds to.
//
// The surface, per kind, is:
//
//	GET    /control-plane/resources/:kind          -> list
//	POST   /control-plane/resources/:kind          -> create  (returns a handle)
//	GET    /control-plane/resources/:kind/:id       -> read    (returns the live spec)
//	PUT    /control-plane/resources/:kind/:id       -> update
//	DELETE /control-plane/resources/:kind/:id       -> delete
//
// Every success response is wrapped as {"data": <payload>} (list: an array
// payload); the client unwraps it in one place, doURL.
//
// Every org-scoped request carries an org-admin bearer token and the canonical
// X-Xema-Org-Id tenant header. The control plane derives the authoritative org
// from the verified token; the header is sent for tenant routing parity. For
// kind `org` the org-scoped surface only reads/updates the caller's own org;
// create/delete are refused 403 ORG_LIFECYCLE_IS_INSTALLATION_SCOPED.
//
// Org lifecycle lives on the installation surface, which needs a
// platform_admin token. The X-Xema-Org-Id header is still sent (the platform
// middleware requires it of every user token) but the installation routes
// ignore it and authorize on platform_admin alone; installation authority never
// implies org admin, and vice versa:
//
//	GET    /control-plane/installation/orgs        -> list
//	POST   /control-plane/installation/orgs        -> create  (returns a handle)
//	GET    /control-plane/installation/orgs/:id     -> read
//	PUT    /control-plane/installation/orgs/:id     -> update
//	DELETE /control-plane/installation/orgs/:id     -> delete
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"golang.org/x/oauth2"
)

// orgHeader is the canonical Xema tenant-routing header.
const orgHeader = "X-Xema-Org-Id"

// Client talks to a single control-plane-api endpoint, for a single org or, with
// no org, as an operator limited to installation routes.
type Client struct {
	endpoint string
	org      string
	// tokens yields the bearer for every request; a re-minting source renews it
	// before it expires, so a long run never outlives its credential.
	tokens oauth2.TokenSource
	http   *http.Client
	// orgPending marks a client built while the provider's org is still an
	// unknown value (plan time, org fed from another resource). It can be handed
	// to resources so they plan, but it never issues a request.
	orgPending bool
	// apiBaseURL is the gateway base URL for the services outside the control
	// plane; empty when the provider sets none (see WithAPIBaseURL).
	apiBaseURL string
	// now and pause are the clock of the waits between re-sent requests.
	now   func() time.Time
	pause func(context.Context, time.Duration) error
}

// New constructs a Client. endpoint is the control-plane base URL (any trailing
// slash is trimmed); org and token are the org id and a static bearer. Use
// WithTokenSource for a bearer that is re-minted before it expires.
func New(endpoint, org, token string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Client{
		endpoint: strings.TrimRight(endpoint, "/"),
		org:      org,
		tokens:   oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token, TokenType: "Bearer"}),
		http:     httpClient,
		now:      time.Now,
		pause:    sleepContext,
	}
}

// NewOrgPending constructs a Client for a plan in which the provider's org is
// not yet known. Every request on it fails: the org is never guessed.
func NewOrgPending(endpoint, token string, httpClient *http.Client) *Client {
	c := New(endpoint, "", token, httpClient)
	c.orgPending = true
	return c
}

// WithTokenSource replaces the static bearer by a source asked on every
// request. It returns c.
func (c *Client) WithTokenSource(tokens oauth2.TokenSource) *Client {
	c.tokens = tokens
	return c
}

// Org is the organization the client speaks for, empty without one.
func (c *Client) Org() string { return c.org }

// HasOrg reports whether the client is bound to an org. A client without one
// runs in operator mode and may only call installation-scoped routes.
func (c *Client) HasOrg() bool {
	return c.org != "" || c.orgPending
}

// Org is the org the client is bound to, empty in operator mode and while the
// org is pending.
func (c *Client) Org() string {
	return c.org
}

// Handle is the create-time response: the service-minted physical id plus the
// stable managed key proving IaC ownership.
type Handle struct {
	Kind       string `json:"kind"`
	PhysicalID string `json:"physicalId"`
	ManagedKey string `json:"managedKey"`
	// OneTimeOutputs carries values the service returns on create only and
	// never again (a service principal's first client secret). Absent for
	// kinds that have none. They are secrets: never log them.
	OneTimeOutputs map[string]string `json:"oneTimeOutputs,omitempty"`
	// Owner is the org create's answer for the requested first owner (org kind
	// only); absent when no owner was requested.
	Owner *OrgOwnerOutcome `json:"owner,omitempty"`
	// Refusal is present only on a create/update answer.
	Refusal *Refusal `json:"refusal,omitempty"`
}

// Refusal says why the service saved a resource but did not put it in effect.
type Refusal struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// OrgOwnerOutcome is how an org's requested first owner was applied: Outcome
// is "member" (an existing account) or "invited" (a new address, invitation
// sent). Delivery is the invitation mail's outcome, present when invited.
type OrgOwnerOutcome struct {
	Outcome  string            `json:"outcome"`
	Delivery *OrgOwnerDelivery `json:"delivery,omitempty"`
}

// OrgOwnerDelivery is the outcome of the owner invitation mail ("SENT", ...).
type OrgOwnerDelivery struct {
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
}

// Resource is the read-back view of a managed resource.
type Resource struct {
	Kind       string         `json:"kind"`
	PhysicalID string         `json:"physicalId"`
	ManagedKey string         `json:"managedKey"`
	Spec       map[string]any `json:"spec"`
	// Status is the read-only, service-reported state of a kind that has one
	// (absent for kinds that do not); it is never part of the declared spec.
	Status map[string]any `json:"status,omitempty"`
	// Refusal is present only on a create/update answer; a plain read carries
	// none.
	Refusal *Refusal `json:"refusal,omitempty"`
}

// APIError is a non-2xx response from the control plane. The Code/Message are
// surfaced from the JSON error envelope when present so a 501 NOT_WIRED or a
// 4xx from the owning service reads clearly. A refusal answered as an RFC 9457
// problem document states its text in Detail (Title as a fallback) and, when
// the door says why, DenyCode; Text() reads whichever the response carries.
type APIError struct {
	Status   int
	Code     string `json:"code"`
	Message  string `json:"message"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	DenyCode string `json:"denyCode"`
	// Reason is the typed stop reason an error carries when it has one (a
	// biome install's refused consent names why it stopped); empty otherwise.
	Reason string `json:"reason"`
	// Stage is when a biome install's consent refusal happened, `before-run`
	// or `after-run`; empty when the server does not report it.
	Stage string `json:"stage"`
	// BindingID is the live binding an authorization-binding create refused to
	// adopt (409 AUTHORIZATION_BINDING_ALREADY_EXISTS); empty otherwise.
	BindingID string `json:"bindingId"`
	// RoleName, Biome and Role are what a 422 ROLE_NAME_UNRESOLVED names: the
	// declared `<domain>:<role>`, its biome domain and its role; empty otherwise.
	RoleName string `json:"roleName"`
	Biome    string `json:"biome"`
	Role     string `json:"role"`
	// Service is the gateway service the request went to (`authorization-api`);
	// empty for a control-plane call.
	Service string `json:"-"`
	// UpstreamCode is the code of the service behind the control plane, when
	// the answer relays its refusal.
	UpstreamCode string `json:"upstreamCode"`
	// Total and InUse are what a refusal to retire a resource in use names:
	// how many things use it, and the first of them; empty otherwise.
	Total int           `json:"total"`
	InUse []ResourceUse `json:"inUse"`
	body  string
	// retryNote and cause are set when the client gave up re-sending.
	retryNote string
	cause     error
}

// Unwrap is the context error that ended the retries, when one did.
func (e *APIError) Unwrap() error { return e.cause }

// Text is the human-readable reason of the refusal: the envelope's message, else
// the problem document's detail, else its title; with the deny code appended
// when the response states one, and with how long it was retried when the client
// gave up. Empty when there is none of these.
func (e *APIError) Text() string {
	text := e.refusalText()
	switch {
	case e.retryNote == "":
		return text
	case text == "":
		return e.retryNote
	default:
		return text + " (" + e.retryNote + ")"
	}
}

func (e *APIError) refusalText() string {
	text := e.Message
	if text == "" {
		text = e.Detail
	}
	if text == "" {
		text = e.Title
	}
	if e.DenyCode != "" {
		if text == "" {
			return "denyCode " + e.DenyCode
		}
		return text + " (denyCode " + e.DenyCode + ")"
	}
	return text
}

// maxErrorBodyEcho bounds the raw body appended to an error with a code but no message.
const maxErrorBodyEcho = 500

func (e *APIError) Error() string {
	who := "control-plane"
	if e.Service != "" {
		who = e.Service
	}
	text := e.Text()
	if e.Code != "" || text != "" {
		if text == "" && e.body != "" {
			body := e.body
			if len(body) > maxErrorBodyEcho {
				body = body[:maxErrorBodyEcho] + "..."
			}
			return fmt.Sprintf("%s responded %d: %s %s", who, e.Status, e.Code, body)
		}
		return fmt.Sprintf("%s responded %d: %s %s", who, e.Status, e.Code, text)
	}
	return fmt.Sprintf("%s responded %d: %s", who, e.Status, e.body)
}

func (c *Client) url(kind, id string) string {
	if id == "" {
		return fmt.Sprintf("%s/control-plane/resources/%s", c.endpoint, kind)
	}
	// The id is one path segment: a composite id (a role assignment's
	// `<roleId>:<subjectKind>:<subjectRef>`) may hold characters a path
	// segment cannot carry raw, so it is escaped.
	return fmt.Sprintf("%s/control-plane/resources/%s/%s", c.endpoint, kind, neturl.PathEscape(id))
}

func (c *Client) do(ctx context.Context, method, kind, id string, body any, out any) error {
	return c.doURL(ctx, method, c.url(kind, id), body, out)
}

func (c *Client) installationOrgURL(id string) string {
	if id == "" {
		return c.endpoint + "/control-plane/installation/orgs"
	}
	return fmt.Sprintf("%s/control-plane/installation/orgs/%s", c.endpoint, id)
}

func (c *Client) doURL(ctx context.Context, method, url string, body any, out any) error {
	return c.doURLWithHeaders(ctx, method, url, nil, body, out)
}

// doURLWithHeaders is doURL with extra request headers (an Idempotency-Key).
func (c *Client) doURLWithHeaders(ctx context.Context, method, url string, headers map[string]string, body any, out any) error {
	return c.doRequest(ctx, method, url, headers, body, out, true)
}

// doRequest is the one request path. withOrg says the call is org-scoped: it
// refuses an org-pending client and sends the X-Xema-Org-Id header. An
// installation-scoped call (withOrg false) depends on neither.
func (c *Client) doRequest(ctx context.Context, method, url string, headers map[string]string, body any, out any, withOrg bool) error {
	_, raw, err := c.send(ctx, method, url, headers, body, withOrg)
	if err != nil {
		return err
	}
	if out != nil && len(raw) > 0 {
		return decodeData(raw, out)
	}
	return nil
}

// response is what send reports of an answer.
type response struct {
	status int
	// retryAfter is the Retry-After header in seconds; negative when absent or
	// not a non-negative integer.
	retryAfter time.Duration
}

// encodeBody is the JSON of a request body; nil for a request without one.
func encodeBody(body any) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal request body: %w", err)
	}
	return buf, nil
}

// roundTrip sends payload once and returns the answer. A non-2xx answer is the
// APIError; the response then still carries the status and Retry-After.
func (c *Client) roundTrip(ctx context.Context, method, url string, headers map[string]string, payload []byte, withOrg bool) (response, []byte, error) {
	if withOrg && c.orgPending {
		return response{}, nil, fmt.Errorf("the provider org is not known yet; it cannot be used before apply")
	}
	var rdr io.Reader
	if payload != nil {
		rdr = bytes.NewReader(payload)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, rdr)
	if err != nil {
		return response{}, nil, fmt.Errorf("build request: %w", err)
	}
	var tok *oauth2.Token
	if cs, ok := c.tokens.(ContextTokenSource); ok {
		tok, err = cs.TokenContext(ctx)
	} else {
		tok, err = c.tokens.Token()
	}
	if err != nil {
		return response{}, nil, fmt.Errorf("obtain bearer token: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	if withOrg && c.org != "" {
		req.Header.Set(orgHeader, c.org)
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return response{}, nil, fmt.Errorf("call control-plane: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return response{}, nil, fmt.Errorf("read response: %w", err)
	}

	out := response{status: resp.StatusCode, retryAfter: -1}
	if secs, perr := strconv.Atoi(resp.Header.Get("Retry-After")); perr == nil && secs >= 0 {
		out.retryAfter = time.Duration(secs) * time.Second
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := &APIError{Status: resp.StatusCode, body: string(raw)}
		_ = json.Unmarshal(raw, apiErr) // best-effort envelope decode
		return out, nil, apiErr
	}
	return out, raw, nil
}

// dataEnvelope is the success envelope every control-plane-api route answers
// with: {"data": <payload>}. Errors are not enveloped (see APIError).
type dataEnvelope struct {
	Data json.RawMessage `json:"data"`
}

// decodeData unwraps the control-plane success envelope into out. A body with no
// `data` member is refused: a bare payload would otherwise decode to empty
// fields and taint state silently.
func decodeData(raw []byte, out any) error {
	var env dataEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("decode response envelope: %w", err)
	}
	if len(env.Data) == 0 {
		return fmt.Errorf("decode response: missing the {\"data\": ...} envelope")
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return fmt.Errorf("decode response data: %w", err)
	}
	return nil
}

// SpecBody is the create/update request body: the kind-native spec forwarded
// verbatim to the owning service.
type specBody struct {
	Spec map[string]any `json:"spec"`
}

// Create posts a new resource of kind and returns its handle.
func (c *Client) Create(ctx context.Context, kind string, spec map[string]any) (*Handle, error) {
	var h Handle
	if err := c.do(ctx, http.MethodPost, kind, "", specBody{Spec: spec}, &h); err != nil {
		return nil, err
	}
	return &h, nil
}

// defaultAsyncRetryAfter is the wait before re-sending a pending long-running
// request whose 202 carried no Retry-After.
const defaultAsyncRetryAfter = 5 * time.Second

// pendingOperation is the body of a 202: the long-running operation is still
// running.
type pendingOperation struct {
	State       string `json:"state"`
	OperationID string `json:"operationId"`
	Stage       string `json:"stage"`
}

// CreateAsync is Create for a long-running kind: it opts in to a 202 (`Prefer:
// respond-async`) and, while the control plane answers 202, waits Retry-After
// and sends the identical request again with the same idempotencyKey. Any other
// answer ends the loop; only ctx bounds this wait.
func (c *Client) CreateAsync(ctx context.Context, kind string, spec map[string]any, idempotencyKey string) (*Handle, error) {
	var h Handle
	if err := c.doAsync(ctx, http.MethodPost, c.url(kind, ""), specBody{Spec: spec}, idempotencyKey, &h); err != nil {
		return nil, err
	}
	return &h, nil
}

// DeleteAsync is Delete for a long-running kind; see CreateAsync.
func (c *Client) DeleteAsync(ctx context.Context, kind, id, idempotencyKey string) error {
	return c.doAsync(ctx, http.MethodDelete, c.url(kind, id), nil, idempotencyKey, nil)
}

func (c *Client) doAsync(ctx context.Context, method, url string, body any, idempotencyKey string, out any) error {
	headers := map[string]string{"Idempotency-Key": idempotencyKey, "Prefer": "respond-async"}
	for {
		res, raw, err := c.send(ctx, method, url, headers, body, true)
		if err != nil {
			return err
		}
		if res.status != http.StatusAccepted {
			if out != nil && len(raw) > 0 {
				return decodeData(raw, out)
			}
			return nil
		}
		var pending pendingOperation
		if err := decodeData(raw, &pending); err != nil {
			return fmt.Errorf("decode pending operation: %w", err)
		}
		wait := res.retryAfter
		if wait < 0 {
			wait = defaultAsyncRetryAfter
		}
		tflog.Info(ctx, "long-running operation still pending", map[string]any{
			"operation_id": pending.OperationID,
			"stage":        pending.Stage,
			"retry_after":  wait.String(),
		})
		if err := c.pause(ctx, wait); err != nil {
			return fmt.Errorf("wait for operation %s (stage %q): %w", pending.OperationID, pending.Stage, err)
		}
	}
}

// Resolvable asks whether the references spec names resolve in the caller's
// org now (POST /control-plane/resources/:kind/resolvable): the kind's own
// check, the one a stack plan runs. It reads only. nil is 204; a reference that
// does not resolve is the kind's 422 APIError.
func (c *Client) Resolvable(ctx context.Context, kind string, spec map[string]any) error {
	return c.doURL(ctx, http.MethodPost, c.url(kind, "")+"/resolvable", specBody{Spec: spec}, nil)
}

// OrgKnown reports whether the client is bound to a known org: it can issue an
// org-scoped request now (not an operator client, not one whose org is pending).
func (c *Client) OrgKnown() bool {
	return c.org != "" && !c.orgPending
}

// Read fetches a single resource by physical id. A 404 surfaces as an APIError
// with Status 404 so callers can treat it as "gone".
func (c *Client) Read(ctx context.Context, kind, id string) (*Resource, error) {
	var r Resource
	if err := c.do(ctx, http.MethodGet, kind, id, nil, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// ListByManagedKey lists resources of kind whose managed key is managedKey
// (GET /control-plane/resources/<kind>?managedKey=<key>). The control plane
// filters server-side; callers still verify each item's ManagedKey.
func (c *Client) ListByManagedKey(ctx context.Context, kind, managedKey string) ([]Resource, error) {
	var out []Resource
	u := c.url(kind, "") + "?managedKey=" + neturl.QueryEscape(managedKey)
	if err := c.doURL(ctx, http.MethodGet, u, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Update replaces the spec of a resource by physical id and returns the
// read-back resource.
func (c *Client) Update(ctx context.Context, kind, id string, spec map[string]any) (*Resource, error) {
	var r Resource
	if err := c.do(ctx, http.MethodPut, kind, id, specBody{Spec: spec}, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Delete removes a resource by physical id.
func (c *Client) Delete(ctx context.Context, kind, id string) error {
	return c.do(ctx, http.MethodDelete, kind, id, nil, nil)
}

// RotatedCredential is the answer to a service principal credential rotation.
// ClientSecret is a secret delivered once; Replayed is true when the service
// answered an idempotent replay (in which case it holds no secret).
type RotatedCredential struct {
	CredentialRevision int64  `json:"credentialRevision"`
	ClientID           string `json:"clientId"`
	// Audience is the one audience the credential is bound to; absent when the
	// service reports none (several audiences, or an older service).
	Audience      string `json:"audience,omitempty"`
	TokenEndpoint string `json:"tokenEndpoint"`
	ClientSecret  string `json:"clientSecret"`
	Replayed      bool   `json:"replayed"`
}

type credentialRotationBody struct {
	OverlapSeconds int64 `json:"overlapSeconds"`
}

// RotateServicePrincipalCredential issues a new client secret for a service
// principal (POST /control-plane/resources/service-principal/:id/credential-rotations).
// The previous secret stays valid for overlapSeconds. The idempotency key makes a
// retried request answer a replay, which carries no secret (the service refuses
// it with SERVICE_PRINCIPAL_SECRET_NOT_DELIVERED).
func (c *Client) RotateServicePrincipalCredential(ctx context.Context, id string, overlapSeconds int64, idempotencyKey string) (*RotatedCredential, error) {
	var out RotatedCredential
	u := c.url("service-principal", id) + "/credential-rotations"
	headers := map[string]string{"Idempotency-Key": idempotencyKey}
	if err := c.doURLWithHeaders(ctx, http.MethodPost, u, headers, credentialRotationBody{OverlapSeconds: overlapSeconds}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateInstallationOrg creates an org on the installation surface
// (POST /control-plane/installation/orgs). It needs a platform_admin token; the
// org header is sent but ignored by the route.
func (c *Client) CreateInstallationOrg(ctx context.Context, spec map[string]any) (*Handle, error) {
	var h Handle
	if err := c.doURL(ctx, http.MethodPost, c.installationOrgURL(""), specBody{Spec: spec}, &h); err != nil {
		return nil, err
	}
	return &h, nil
}

// ReadInstallationOrg fetches an org by id on the installation surface. A 404
// surfaces as an APIError with Status 404.
func (c *Client) ReadInstallationOrg(ctx context.Context, id string) (*Resource, error) {
	var r Resource
	if err := c.doURL(ctx, http.MethodGet, c.installationOrgURL(id), nil, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// UpdateInstallationOrg replaces an org's spec on the installation surface.
func (c *Client) UpdateInstallationOrg(ctx context.Context, id string, spec map[string]any) (*Resource, error) {
	var r Resource
	if err := c.doURL(ctx, http.MethodPut, c.installationOrgURL(id), specBody{Spec: spec}, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// DeleteInstallationOrg deletes an org on the installation surface.
func (c *Client) DeleteInstallationOrg(ctx context.Context, id string) error {
	return c.doURL(ctx, http.MethodDelete, c.installationOrgURL(id), nil, nil)
}

// IsNotFound reports whether err is an APIError with a 404 status.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound
}

// AsAPIError returns the control-plane error carrying code, or nil when err is
// not one.
func AsAPIError(err error, code string) *APIError {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Code == code {
		return apiErr
	}
	return nil
}

// IsConflict reports whether err is an APIError with a 409 status, which the
// owning service uses for an optimistic-concurrency refusal.
func IsConflict(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict
}
