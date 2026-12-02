package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/gin-gonic/gin"

	gen "github.com/mirasoth/flowspace/internal/apigen"
)

const (
	specPath     = "../../openapi/flowspace.yaml"
	baselinePath = "../../openapi/baseline/flowspace-0.1.0.yaml"
)

var httpMethods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// fakeHandler satisfies the generated ServerInterface without any business
// dependencies. Embedded interface methods that a test never calls are nil.
type fakeHandler struct {
	gen.ServerInterface
}

func (fakeHandler) GetMe(c *gin.Context) {
	c.JSON(http.StatusOK, gen.Identity{OwnerId: "contract-test", Kind: gen.IdentityKindUser})
}

func okHealthz(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func loadSpec(t *testing.T, path string) *openapi3.T {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromFile(path)
	if err != nil {
		t.Fatalf("load %s: %v", path, err)
	}
	// The v0.1.0 spec documents one $ref property with a sibling
	// `description`. Strict OAS 3.0 validation rejects that legacy wording, so
	// allow exactly that sibling field; every other rule stays enforced.
	if err := doc.Validate(context.Background(), openapi3.AllowExtraSiblingFields("description")); err != nil {
		t.Fatalf("validate %s: %v", path, err)
	}
	return doc
}

func operationFor(item *openapi3.PathItem, method string) *openapi3.Operation {
	if item == nil {
		return nil
	}
	switch method {
	case http.MethodGet:
		return item.Get
	case http.MethodPost:
		return item.Post
	case http.MethodPut:
		return item.Put
	case http.MethodPatch:
		return item.Patch
	case http.MethodDelete:
		return item.Delete
	}
	return nil
}

func operationKeys(doc *openapi3.T) []string {
	var keys []string
	for _, path := range doc.Paths.InMatchingOrder() {
		item := doc.Paths.Value(path)
		for _, method := range httpMethods {
			if operationFor(item, method) != nil {
				keys = append(keys, method+" "+path)
			}
		}
	}
	sort.Strings(keys)
	return keys
}

// assertSubset fails if any element of subset is missing from superset.
func assertSubset(t *testing.T, label string, superset, subset []string) {
	t.Helper()
	set := map[string]struct{}{}
	for _, v := range superset {
		set[v] = struct{}{}
	}
	for _, v := range subset {
		if _, ok := set[v]; !ok {
			t.Errorf("%s: unexpected new value %q (would break existing clients)", label, v)
		}
	}
}

// TestContractEmbeddedSpecMatchesSource is the runtime counterpart of the
// generated-code drift check: the spec embedded in server.gen.go must describe
// exactly the same operations as the source of truth on disk.
func TestContractEmbeddedSpecMatchesSource(t *testing.T) {
	disk := loadSpec(t, specPath)
	embedded, err := gen.GetSwagger()
	if err != nil {
		t.Fatalf("decode embedded spec: %v", err)
	}
	want, got := operationKeys(disk), operationKeys(embedded)
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("generated code is stale: spec has %v, embedded spec has %v", want, got)
	}
	// The baseline publishes 27 operations. Additive new operations are
	// allowed; a smaller count means the versioned contract lost an endpoint.
	if len(want) < 27 {
		t.Fatalf("operations were removed from /v1 (%d < baseline 27)", len(want))
	}
}

// TestContractRoutesMatchSpec verifies the generated gin route table covers
// exactly the paths/methods published in the spec.
func TestContractRoutesMatchSpec(t *testing.T) {
	gin.SetMode(gin.TestMode)
	doc := loadSpec(t, specPath)
	router, err := NewRouter(fakeHandler{}, okHealthz, Options{})
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	paramPattern := regexp.MustCompile(`\{([^{}]+)\}`)
	ginParamPattern := regexp.MustCompile(`:([A-Za-z0-9_]+)`)

	registered := map[string]struct{}{}
	for _, route := range router.Routes() {
		registered[route.Method+" "+route.Path] = struct{}{}
		if strings.HasPrefix(route.Path, V1Prefix) {
			// Every versioned route must exist in the spec. Gin spells path
			// parameters as :name, OpenAPI as {name}.
			specPathKey := ginParamPattern.ReplaceAllString(route.Path, `{$1}`)
			found := false
			for _, key := range operationKeys(doc) {
				if key == route.Method+" "+specPathKey {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("route %s %s is not declared in the spec", route.Method, specPathKey)
			}
		}
	}
	for _, path := range doc.Paths.InMatchingOrder() {
		ginPath := paramPattern.ReplaceAllString(path, `:${1}`)
		for _, method := range httpMethods {
			if operationFor(doc.Paths.Value(path), method) == nil {
				continue
			}
			if _, ok := registered[method+" "+ginPath]; !ok {
				t.Errorf("spec operation %s %s has no registered route", method, path)
			}
		}
	}
}

// TestContractNoBreakingChangesFromBaseline guards the decidable breaking
// subset documented in docs/api-contract.md §2.
func TestContractNoBreakingChangesFromBaseline(t *testing.T) {
	base := loadSpec(t, baselinePath)
	cur := loadSpec(t, specPath)

	// 1. Paths and operations may be added, never removed.
	baseOps, curOps := operationKeys(base), operationKeys(cur)
	curSet := map[string]struct{}{}
	for _, k := range curOps {
		curSet[k] = struct{}{}
	}
	for _, k := range baseOps {
		if _, ok := curSet[k]; !ok {
			t.Errorf("breaking: operation removed: %s", k)
		}
	}

	// 2. Schemas: properties may be added, never removed or retyped; required
	// fields may not be added; enum values may not be removed.
	for name, baseRef := range base.Components.Schemas {
		curRef, ok := cur.Components.Schemas[name]
		if !ok {
			t.Errorf("breaking: schema removed: %s", name)
			continue
		}
		if baseRef.Value == nil || curRef.Value == nil {
			continue
		}
		b, c := baseRef.Value, curRef.Value
		assertSubset(t, "schema "+name+" required fields", b.Required, c.Required)
		for prop, bProp := range b.Properties {
			cProp, ok := c.Properties[prop]
			if !ok {
				t.Errorf("breaking: %s.%s removed", name, prop)
				continue
			}
			if bProp.Value == nil || cProp.Value == nil {
				continue
			}
			if !reflect.DeepEqual(bProp.Value.Type, cProp.Value.Type) {
				t.Errorf("breaking: %s.%s type changed from %v to %v", name, prop, bProp.Value.Type, cProp.Value.Type)
			}
		}
		for _, v := range b.Enum {
			if !containsEnum(c.Enum, v) {
				t.Errorf("breaking: %s enum value removed: %v", name, v)
			}
		}
	}

	// 3. Required parameters may not be added to an existing operation, and
	// response status codes declared in the baseline may not disappear.
	for _, path := range base.Paths.InMatchingOrder() {
		baseItem, curItem := base.Paths.Value(path), cur.Paths.Value(path)
		for _, method := range httpMethods {
			bOp, cOp := operationFor(baseItem, method), operationFor(curItem, method)
			if bOp == nil || cOp == nil {
				continue
			}
			label := method + " " + path
			assertSubset(t, label+" required parameters",
				requiredParams(baseItem, bOp), requiredParams(curItem, cOp))
			if bOp.Responses != nil && cOp.Responses != nil {
				for status := range bOp.Responses.Map() {
					if cOp.Responses.Value(status) == nil {
						t.Errorf("breaking: %s response %s removed", label, status)
					}
				}
			}
		}
	}
}

func requiredParams(item *openapi3.PathItem, op *openapi3.Operation) []string {
	var names []string
	appendParams := func(params openapi3.Parameters) {
		for _, p := range params {
			if p.Value != nil && p.Value.Required {
				names = append(names, p.Value.In+":"+p.Value.Name)
			}
		}
	}
	if item != nil {
		appendParams(item.Parameters)
	}
	if op != nil {
		appendParams(op.Parameters)
	}
	return names
}

func containsEnum(haystack []any, needle any) bool {
	for _, v := range haystack {
		if fmt.Sprint(v) == fmt.Sprint(needle) {
			return true
		}
	}
	return false
}

// TestContractErrorEnvelope pins the uniform, additive error shape.
func TestContractErrorEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(requestIDMiddleware())
	router.GET("/error", func(c *gin.Context) {
		RespondError(c, http.StatusNotFound, "", "not found")
	})
	router.GET("/boom", func(c *gin.Context) {
		LogInternalError(fmt.Errorf("postgres dsn=super-secret"))
		RespondError(c, http.StatusInternalServerError, "", "internal server error")
	})

	for _, tc := range []struct {
		path, code, message string
		status              int
	}{
		{"/error", "not_found", "not found", http.StatusNotFound},
		{"/boom", "internal", "internal server error", http.StatusInternalServerError},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != tc.status {
			t.Fatalf("%s: status %d, want %d", tc.path, rec.Code, tc.status)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: invalid JSON: %v", tc.path, err)
		}
		if body["code"] != float64(tc.status) || body["message"] != tc.message || body["error"] != tc.code {
			t.Errorf("%s: unexpected error envelope %v", tc.path, body)
		}
		if rid, _ := body["request_id"].(string); rid == "" || rid != rec.Header().Get(RequestIDHeader) {
			t.Errorf("%s: request id missing or inconsistent: %v", tc.path, body)
		}
		if strings.Contains(rec.Body.String(), "super-secret") {
			t.Errorf("%s: internal error detail leaked to the client", tc.path)
		}
	}

	if MachineCode(http.StatusTooManyRequests) != "too_many_requests" || MachineCode(418) != "error" {
		t.Error("machine-code mapping is unstable")
	}
}

// TestContractHealthzBasePath pins the boundary between the operational probe
// and the versioned API, including prefixed deployments.
func TestContractHealthzBasePath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router, err := NewRouter(fakeHandler{}, okHealthz, Options{BasePath: "/v1/flowspace"})
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/healthz", http.StatusOK},
		{"/v1/flowspace/healthz", http.StatusOK},
		{"/v1/flowspace/v1/me", http.StatusOK},
		{"/v1/me", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != tc.want {
			t.Errorf("GET %s: status %d, want %d", tc.path, rec.Code, tc.want)
		}
	}
}

// TestContractCORS pins the opt-in, allowlist-only, /v1-scoped behavior.
func TestContractCORS(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router, err := NewRouter(fakeHandler{}, okHealthz, Options{
		CORSAllowedOrigins: "http://allowed.example, https://second.example",
	})
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}

	preflight := httptest.NewRequest(http.MethodOptions, "/v1/me", nil)
	preflight.Header.Set("Origin", "http://allowed.example")
	preflight.Header.Set("Access-Control-Request-Method", http.MethodGet)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, preflight)
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "http://allowed.example" {
		t.Fatalf("allowed preflight: status=%d headers=%v", rec.Code, rec.Header())
	}
	if rec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Error("CORS must never advertise credentials")
	}

	for _, tc := range []struct {
		name, path, origin string
		wantCORS           bool
	}{
		{"unlisted origin", "/v1/me", "http://evil.example", false},
		{"healthz excluded", "/healthz", "http://allowed.example", false},
		{"no origin", "/v1/me", "", false},
		{"second allowlisted origin", "/v1/me", "https://second.example", true},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		aca := rec.Header().Get("Access-Control-Allow-Origin")
		if (aca != "") != tc.wantCORS {
			t.Errorf("%s: unexpected CORS header %q", tc.name, aca)
		}
		if tc.wantCORS && aca != tc.origin {
			t.Errorf("%s: origin was reflected incorrectly: %q", tc.name, aca)
		}
	}

	for _, bad := range []string{"*", "http://host/path", "ftp://host", "http://user@host"} {
		if _, err := NewRouter(fakeHandler{}, okHealthz, Options{CORSAllowedOrigins: bad}); err == nil {
			t.Errorf("invalid CORS origin %q was accepted", bad)
		}
	}
}

// TestContractPaginationClamping pins the documented bounds.
func TestContractPaginationClamping(t *testing.T) {
	intPtr := func(v int) *int { return &v }
	for _, tc := range []struct {
		in   *int
		want int
	}{
		{nil, DefaultLimit}, {intPtr(-5), DefaultLimit}, {intPtr(0), DefaultLimit},
		{intPtr(1), 1}, {intPtr(100), 100}, {intPtr(1001), MaxLimit},
	} {
		if got := ClampLimit(tc.in); got != tc.want {
			t.Errorf("ClampLimit(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
	for _, tc := range []struct {
		in   *int
		want int
	}{
		{nil, DefaultOffset}, {intPtr(-1), DefaultOffset}, {intPtr(42), 42},
		{intPtr(MaxOffset + 1), MaxOffset},
	} {
		if got := ClampOffset(tc.in); got != tc.want {
			t.Errorf("ClampOffset(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
	for _, tc := range []struct {
		in   *int
		want int
	}{
		{nil, DefaultSearchLimit}, {intPtr(0), DefaultSearchLimit},
		{intPtr(50), 50}, {intPtr(500), MaxSearchLimit},
	} {
		if got := ClampSearchLimit(tc.in); got != tc.want {
			t.Errorf("ClampSearchLimit(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestContractNormalizeBasePath(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		wantErr  bool
	}{
		{"", "", false}, {"/v1/flowspace/", "/v1/flowspace", false},
		{"v1/flowspace", "", true}, {"/a//b", "", true}, {"/a/../b", "", true},
	} {
		got, err := NormalizeBasePath(tc.in)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("NormalizeBasePath(%q) = %q, %v; want %q, err=%v", tc.in, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestContractBaselineFileExists(t *testing.T) {
	if _, err := filepath.Abs(baselinePath); err != nil {
		t.Fatalf("baseline path: %v", err)
	}
	if loadSpec(t, baselinePath).Info.Version != "0.1.0" {
		t.Error("frozen baseline must stay at version 0.1.0")
	}
}

// TestContractAdditiveSessionCapabilities pins the additive-only shape of the
// session update and structured-reference capabilities: no existing field may
// become required and no dedicated rename action may be introduced.
func TestContractAdditiveSessionCapabilities(t *testing.T) {
	doc := loadSpec(t, specPath)
	path := "/v1/workspaces/{workspaceId}/sessions/{sessionId}"

	item := doc.Paths.Value(path)
	if item == nil {
		t.Fatalf("path %s is missing", path)
	}
	if item.Patch == nil || item.Patch.OperationID != "updateSession" {
		t.Errorf("%s: updateSession PATCH operation is missing", path)
	}
	if item.Post != nil {
		t.Errorf("%s: rename must not be modelled as a POST action", path)
	}

	schema := func(name string) *openapi3.Schema {
		ref, ok := doc.Components.Schemas[name]
		if !ok || ref.Value == nil {
			t.Fatalf("schema %s is missing", name)
		}
		return ref.Value
	}
	hasRequired := func(s *openapi3.Schema, name string) bool {
		for _, f := range s.Required {
			if f == name {
				return true
			}
		}
		return false
	}

	// SessionCreate.name stays optional: default session names are a client
	// convention, not a server requirement.
	if create := schema("SessionCreate"); hasRequired(create, "name") {
		t.Error("breaking: SessionCreate.name became required")
	}

	// SessionPrompt.references is optional and bounded; message stays the only
	// required field.
	prompt := schema("SessionPrompt")
	if len(prompt.Required) != 1 || prompt.Required[0] != "message" {
		t.Errorf("SessionPrompt required fields changed: %v", prompt.Required)
	}
	refs := prompt.Properties["references"]
	if refs == nil || refs.Value == nil {
		t.Fatal("SessionPrompt.references is missing")
	}
	if hasRequired(prompt, "references") {
		t.Error("breaking: SessionPrompt.references became required")
	}
	if !refs.Value.Type.Is("array") || refs.Value.MaxItems == nil || *refs.Value.MaxItems != 16 {
		t.Errorf("references must be a bounded array (maxItems=16), got type=%v max=%v",
			refs.Value.Type, refs.Value.MaxItems)
	}
	if ref := refs.Value.Items; ref == nil || ref.Ref == "" ||
		!strings.HasSuffix(ref.Ref, "/SessionReference") {
		t.Errorf("references must reuse the SessionReference schema, got %v", ref)
	}

	// Both new schemas exist and SessionUpdate has no required fields (it is a
	// partial update; future fields are additive).
	if update := schema("SessionUpdate"); len(update.Required) != 0 {
		t.Errorf("SessionUpdate must have no required fields, got %v", update.Required)
	}
	if reference := schema("SessionReference"); !hasRequired(reference, "type") ||
		!hasRequired(reference, "path") {
		t.Errorf("SessionReference must require type and path, got %v", reference.Required)
	}
}
