package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestOperationID(t *testing.T) {
	for _, c := range []struct{ method, path, want string }{
		{"get", "/domains", "getDomains"},
		{"get", "/domains/{domain}/dns", "getDomainsByDomainDns"},
		{"post", "/domains/{domain}/dns/dynamic/{id}/reset-password", "postDomainsByDomainDnsDynamicByIdResetPassword"},
		{"get", "/hosting/{id}/php_settings", "getHostingByIdPhpSettings"},
	} {
		if got := operationID(c.method, c.path); got != c.want {
			t.Errorf("operationID(%s %s) = %s, want %s", c.method, c.path, got, c.want)
		}
	}
}

func TestShape(t *testing.T) {
	if shape("/domains/contacts/{id}") != shape("/domains/contacts/{profile}/") {
		t.Error("paths that differ in parameter name and trailing slash should match")
	}
	if shape("/domains/{domain}") == shape("/domains/{domain}/dns") {
		t.Error("different paths should not match")
	}
}

func TestMergeAndNormalize(t *testing.T) {
	official := doc(t, `{
		"openapi": "3.0.1",
		"paths": {
			"/domains/{domain}/dns": {
				"get": {"summary": "Get DNS records", "parameters": [
					{"name": "domain", "in": "path", "required": true},
					{"name": "Accept", "in": "header", "required": true},
					{"name": "Idempotency-Key", "in": "header"}
				]},
				"post": {"operationId": "addDnsRecord", "security": [{"apikey-header-API-key": []}]}
			},
			"/domains/extensions/": {"get": {}}
		},
		"components": {"securitySchemes": {"bearerAuth": {}, "apikey-header-API-key": {}}}
	}`)
	apidog := doc(t, `{
		"paths": {
			"/domains/{name}/dns": {
				"get": {"summary": "must not replace the published one"},
				"delete": {"parameters": [{"name": "name", "in": "path"}]}
			},
			"/whoami": {"get": {}}
		},
		"components": {"responses": {"Not found": {"description": "x"}}}
	}`)

	r := &report{}
	collapse(official, "published spec", r)
	collapse(apidog, "documentation export", r)
	spec := merge(official, apidog, r)
	normalize(spec, r)
	paths := spec["paths"].(map[string]any)

	dns := paths["/domains/{domain}/dns"].(map[string]any)
	get := dns["get"].(map[string]any)
	if get["summary"] != "Get DNS records" {
		t.Error("the published spec should win for operations both have")
	}
	if get["operationId"] != "getDomainsByDomainDns" {
		t.Errorf("missing operationId should be filled in, got %v", get["operationId"])
	}
	if dns["post"].(map[string]any)["operationId"] != "postDomainsByDomainDns" {
		t.Error("the operation name should come from method and path, also when the spec has one")
	}
	params := get["parameters"].([]any)
	if len(params) != 2 || params[1].(map[string]any)["name"] != "Idempotency-Key" {
		t.Errorf("only the Accept header should be removed, got %v", params)
	}
	del, ok := dns["delete"].(map[string]any)
	if !ok {
		t.Fatal("DELETE from the export should be added")
	}
	if del["parameters"].([]any)[0].(map[string]any)["name"] != "domain" {
		t.Error("path parameter should be renamed to match the published path")
	}
	if _, ok := paths["/whoami"]; !ok {
		t.Error("/whoami from the export should be added")
	}
	if _, ok := paths["/domains/extensions"]; !ok {
		t.Error("trailing slash should be removed")
	}
	if _, ok := dns["post"].(map[string]any)["security"]; ok {
		t.Error("per-operation security should be removed")
	}
	schemes := spec["components"].(map[string]any)["securitySchemes"].(map[string]any)
	if len(schemes) != 1 || schemes["bearerAuth"] == nil {
		t.Errorf("only bearerAuth should be left, got %v", schemes)
	}
	if spec["components"].(map[string]any)["responses"].(map[string]any)["Not found"] == nil {
		t.Error("shared responses from the export should be copied")
	}
	if r.total != 5 || len(r.fromExport) != 2 {
		t.Errorf("report: total %d, from export %v", r.total, r.fromExport)
	}
}

func doc(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRedact(t *testing.T) {
	in := map[string]any{"example": []any{"key sb_secret_N7UNabcdefgh12345 and mh_pat_abcdefghijkl", "sb_secret_"}}
	out := redact(in).(map[string]any)["example"].([]any)
	if out[0] != "key sb_secret_EXAMPLE and mh_pat_EXAMPLE" || out[1] != "sb_secret_" {
		t.Errorf("got %v", out)
	}
}

func TestAddFields(t *testing.T) {
	official := doc(t, `{"paths": {"/domains/{domain}": {"put": {"requestBody": {"content": {"application/json": {"schema": {
		"properties": {"nameserver": {"type": "string", "description": "published"}, "dnssec": {"properties": {"alg": {}}}}}}}}}}}}`)
	apidog := doc(t, `{"paths": {"/domains/{domain}": {"put": {"requestBody": {"content": {"application/json": {"schema": {
		"properties": {"nameserver": {"type": "string", "description": "export"}, "nameservers": {"type": "array"}, "dnssec": {"properties": {"alg": {}, "ds": {}}}}}}}}}}}}`)
	r := &report{}
	spec := merge(official, apidog, r)
	props := spec["paths"].(map[string]any)["/domains/{domain}"].(map[string]any)["put"].(map[string]any)["requestBody"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)["properties"].(map[string]any)
	if props["nameservers"] == nil {
		t.Error("a field only the export has should be added")
	}
	if props["dnssec"].(map[string]any)["properties"].(map[string]any)["ds"] == nil {
		t.Error("a nested field only the export has should be added")
	}
	if props["nameserver"].(map[string]any)["description"] != "published" {
		t.Error("what the published spec has should not change")
	}
	if r.fieldsFromExport != 2 {
		t.Errorf("fieldsFromExport = %d, want 2", r.fieldsFromExport)
	}
}

func TestCollapseIsStable(t *testing.T) {
	for i := 0; i < 20; i++ {
		spec := doc(t, `{"paths": {"/domains/contacts/{profile}": {"get": {"summary": "b"}, "delete": {}}, "/domains/contacts/{id}": {"get": {"summary": "a"}}}}`)
		r := &report{}
		collapse(spec, "test", r)
		paths := spec["paths"].(map[string]any)
		item, ok := paths["/domains/contacts/{id}"].(map[string]any)
		if !ok || len(paths) != 1 || item["get"].(map[string]any)["summary"] != "a" || item["delete"] == nil {
			t.Fatalf("run %d: got %v", i, paths)
		}
	}
}

func TestDescribe(t *testing.T) {
	resp := &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{}}
	resp.Header.Set("Server", "nginx")
	resp.Header.Set("Retry-After", "3600")
	resp.Header.Set("Content-Type", "text/html")
	got := describe(resp, []byte("<html>\n  <title>Access   denied</title>\n</html>"))
	want := `HTTP 403, server: nginx, retry-after: 3600, body: "<html> <title>Access denied</title> </html>"`
	if got != want {
		t.Errorf("describe = %s, want %s", got, want)
	}

	long := describe(&http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{}}, []byte(strings.Repeat("x", 400)))
	if !strings.HasPrefix(long, "HTTP 429, body: ") || !strings.HasSuffix(long, `..."`) || len(long) > 330 {
		t.Errorf("describe of a long body = %s", long)
	}
}
