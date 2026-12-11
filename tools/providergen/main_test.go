package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/catalog"
)

func TestDataSourceName(t *testing.T) {
	for path, want := range map[string]string{
		"/whoami":                                  "whoami",
		"/domains":                                 "domains",
		"/domains/{domain}":                        "domain",
		"/domains/{domain}/dns":                    "domain_dns",
		"/domains/contacts":                        "domain_contacts",
		"/domains/contacts/{id}":                   "domain_contact",
		"/domains/dns-templates/{id}":              "domain_dns_template",
		"/hosting/{id}/domains/{domain}/catch-all": "hosting_domain_catch_all",
		"/hosting/{id}/mailboxes/{address}":        "hosting_mailbox",
		"/hosting/{id}/databases/{name}/users":     "hosting_database_users",
		"/vps":                                     "vps",
		"/vps/{id}":                                "vps",
		"/vps/ssh-keys":                            "vps_ssh_keys",
		"/account/users/{id}":                      "account_user",
		"/domains/{domain}/dns/history":            "domain_dns_history",
	} {
		if got := dataSourceName(path); got != want {
			t.Errorf("%s: got %s, want %s", path, got, want)
		}
	}
}

func TestSnake(t *testing.T) {
	for in, want := range map[string]string{
		"pubKey": "pub_key", "ip-addresses": "ip_addresses", "microsoft-365": "microsoft_365",
		"renewal_date": "renewal_date", "IPv6": "ipv6", "365": "_365", "a.b": "a_b",
	} {
		if got := snake(in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

func TestSensitive(t *testing.T) {
	for key, want := range map[string]bool{
		"password": true, "auth_code": true, "jwt_secret": true, "secret_access_key": true,
		"service_role_key": true, "credentials": true, "apiToken": true,
		"password_set": false, "secret_set": false, "transfer_auth_code_required": false,
		"public_key": false, "pubKey": false, "keytag": false, "jwt_expiry": false,
	} {
		if got := sensitive(key); got != want {
			t.Errorf("%s: got %v, want %v", key, got, want)
		}
	}
}

const testSpec = `{
  "components": {"schemas": {"Key": {"type": "object", "properties": {
    "id": {"type": "integer"},
    "private_key": {"type": "string", "description": "The key,\n  in PEM."}
  }}}},
  "paths": {
    "/things": {
      "get": {
        "operationId": "getThings", "summary": "List things",
        "parameters": [
          {"name": "limit", "in": "query", "schema": {"type": "integer"}},
          {"name": "search", "in": "query", "schema": {"type": "string"}}
        ],
        "responses": {"200": {"content": {"application/json": {"schema": {"type": "object", "properties": {
          "status": {"type": "integer"}, "status_description": {"type": "string"},
          "data": {"type": "object", "properties": {
            "limit": {"type": "integer"},
            "count": {"type": "integer"},
            "things": {"type": "array", "items": {"type": "object", "properties": {
              "pubKey": {"type": "string"},
              "key": {"$ref": "#/components/schemas/Key"},
              "labels": {"type": "object", "additionalProperties": {"type": "string"}},
              "extra": {"type": "object"},
              "tags": {"type": "array"}
            }}}
          }}
        }}}}}}
      },
      "post": {"operationId": "postThings", "responses": {"200": {"content": {"application/json": {"schema": {"type": "object", "properties": {"status": {"type": "integer"}}}}}}}}
    },
    "/things/{thing}": {
      "delete": {"operationId": "deleteThingsByThing", "responses": {"200": {"content": {"application/json": {"schema": {"type": "object", "properties": {"status": {"type": "integer"}}}}}}}},
      "get": {
        "operationId": "getThingsByThing",
        "parameters": [{"name": "thing", "in": "path", "required": true, "schema": {"type": "string"}}],
        "responses": {"200": {"content": {"application/json": {"schema": {"type": "object", "properties": {
          "data": {"type": "object", "properties": {
            "thing": {"type": "object", "properties": {"name": {"type": "string"}}},
            "id": {"type": "integer"}
          }}
        }}}}}}
      }
    },
    "/things/{thing}/pdf": {
      "get": {"operationId": "getThingsByThingPdf", "responses": {"200": {"content": {"application/pdf": {}}}}}
    },
    "/things/{thing}/rules": {
      "get": {"operationId": "getThingsByThingRules", "responses": {"200": {"description": "OK"}}}
    },
    "/thing": {
      "get": {"operationId": "getThing", "responses": {"200": {"content": {"application/json": {"schema": {"type": "object", "properties": {
        "data": {"type": "array", "items": {"type": "string"}}
      }}}}}}}
    },
    "/domains/{domain}": {
      "get": {"operationId": "getDomainsByDomain", "responses": {"200": {"content": {"application/json": {"schema": {"type": "object", "properties": {
        "data": {"type": "object", "properties": {"status": {"type": "string"}}}
      }}}}}}}
    }
  }
}`

func testGenerate(t *testing.T, cfg config) *result {
	t.Helper()
	var spec map[string]any
	if err := json.Unmarshal([]byte(testSpec), &spec); err != nil {
		t.Fatal(err)
	}
	res, err := generate(spec, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestGenerate(t *testing.T) {
	var cfg config
	cfg.WrongTypes = []wrongType{{Operation: "getThings", Field: "data.count", Spec: "integer", API: "string"}}
	res := testGenerate(t, cfg)

	byName := map[string]catalog.DataSource{}
	var names []string
	for _, ds := range res.catalog.DataSources {
		byName[ds.Name] = ds
		names = append(names, ds.Name)
	}
	// /thing and /things/{thing} would both be thing; the one that is not an
	// item gets _list. The PDF is not JSON.
	if got, want := strings.Join(names, " "), "domain thing thing_list thing_rules things"; got != want {
		t.Fatalf("data sources: got %s, want %s", got, want)
	}

	things := byName["things"]
	if things.Flatten != "data" || things.Path != "/things" || things.OperationID != "getThings" {
		t.Errorf("things: %+v", things)
	}
	if !strings.HasPrefix(things.Description, "List things.") || !strings.Contains(things.Description, "`GET /things`") {
		t.Errorf("description: %q", things.Description)
	}
	// limit is an input that takes the value of the answer; the attribute
	// with that name is left out. count is a reserved name.
	if got := inputNames(things); got != "limit>limit search" {
		t.Errorf("inputs: %s", got)
	}
	if got := fieldNames(things.Attributes); got != "count_value:integer things:list" {
		t.Errorf("attributes: %s", got)
	}
	item := things.Attributes[1].Elem
	if got := fieldNames(item.Fields); got != "extra:json key:object labels:map pub_key:string tags:json" {
		t.Errorf("fields of a thing: %s", got)
	}
	key := item.Fields[1]
	if got := fieldNames(key.Fields); got != "id:integer private_key:string" {
		t.Errorf("fields of key: %s", got)
	}
	if pk := key.Fields[1]; !pk.Sensitive || pk.Description != "The key, in PEM." || pk.Key != "private_key" {
		t.Errorf("private_key: %+v", pk)
	}
	if item.Fields[3].Key != "pubKey" || item.Fields[2].Elem.Type != catalog.String {
		t.Errorf("fields of a thing: %+v", item.Fields)
	}

	// The answer repeats the path parameter as an object, which is kept
	// under another name.
	thing := byName["thing"]
	if got := inputNames(thing); got != "thing" || thing.Inputs[0].Description != "The `thing` in `/things/{thing}`." {
		t.Errorf("inputs: %+v", thing.Inputs)
	}
	if got := fieldNames(thing.Attributes); got != "id:integer thing_details:object" {
		t.Errorf("attributes: %s", got)
	}
	if got := fieldNames(byName["thing_list"].Attributes); got != "data:list" || byName["thing_list"].Flatten != "" {
		t.Errorf("thing_list: %+v", byName["thing_list"])
	}
	// A parameter that is only in the path is still an input.
	rules := byName["thing_rules"]
	if got := inputNames(rules); got != "thing" || fieldNames(rules.Attributes) != "json:body" {
		t.Errorf("thing_rules: %+v", rules)
	}

	coverage := res.coverage()
	for _, want := range []string{
		"The API has 8 operations. 5 are a data source, 0 are used by a resource and 3 are not in the provider.",
		"| GET | `/things` | data source `mijnhost_things` |",
		"| POST | `/things` | — (no resource: the answer of POST /things does not say which item was made) |",
		"| GET | `/things/{thing}/pdf` | — (the answer is application/pdf, not JSON) |",
	} {
		if !strings.Contains(coverage, want) {
			t.Errorf("coverage misses %q:\n%s", want, coverage)
		}
	}
	feedback := res.feedback(cfg)
	for _, want := range []string{
		"## Answers without a description (1)\n",
		"- `GET /things/{thing}/rules`\n",
		"## Fields without a description (2)\n",
		"| `GET /things` | `data.things[].extra` | an object without a description of its fields |",
		"| `GET /things` | `data.things[].tags` | a list without a description of its items |",
		"| `GET /things` | `data.count` | integer | string |",
	} {
		if !strings.Contains(feedback, want) {
			t.Errorf("feedback misses %q:\n%s", want, feedback)
		}
	}
}

func TestGenerateRejectsUnknownNames(t *testing.T) {
	var spec map[string]any
	if err := json.Unmarshal([]byte(testSpec), &spec); err != nil {
		t.Fatal(err)
	}
	for want, cfg := range map[string]config{
		"getNothing": {WrongTypes: []wrongType{{Operation: "getNothing"}}},
		"data.count of getThings as string": {
			WrongTypes: []wrongType{{Operation: "getThings", Field: "data.count", Spec: "string", API: "integer"}},
		},
		`data.nothing of getThings as integer, but it has ""`: {
			WrongTypes: []wrongType{{Operation: "getThings", Field: "data.nothing", Spec: "integer", API: "string"}},
		},
		"/nothing":          {Skip: map[string]string{"/nothing": "why"}},
		"rules for nothing": {Rules: map[string]map[string][]string{"nothing": {"color": {"set"}}}},
	} {
		if _, err := generate(spec, cfg); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", want, err)
		}
	}
}

func TestPruneConfig(t *testing.T) {
	var spec map[string]any
	if err := json.Unmarshal([]byte(resourceSpec), &spec); err != nil {
		t.Fatal(err)
	}
	cfg := config{
		Skip: map[string]string{
			"/hosting/{id}/redirects": "keep",
			"/gone":                   "drop",
		},
		Rules: map[string]map[string][]string{
			"domain_dns_record": {"name": {"dns_name:domain"}, "gone_attr": {"set"}},
			"gone_resource":     {"name": {"set"}},
		},
		WrongTypes: []wrongType{
			{Operation: "getDomainsByDomain", Field: "data.is_locked", Spec: "boolean", API: "integer"},
			{Operation: "getDomainsByDomain", Field: "data.is_locked", Spec: "string", API: "boolean"},
			{Operation: "getGone", Field: "data.x", Spec: "string", API: "integer"},
		},
	}
	got, changed, err := pruneConfig(spec, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected changed=true")
	}
	if len(got.Skip) != 1 || got.Skip["/hosting/{id}/redirects"] != "keep" {
		t.Errorf("skip: got %v", got.Skip)
	}
	if len(got.Rules) != 1 || len(got.Rules["domain_dns_record"]) != 1 || len(got.Rules["domain_dns_record"]["name"]) != 1 {
		t.Errorf("rules: got %v", got.Rules)
	}
	if len(got.WrongTypes) != 1 || got.WrongTypes[0].Spec != "boolean" {
		t.Errorf("wrong_types: got %v", got.WrongTypes)
	}
	if _, err := generate(spec, got); err != nil {
		t.Errorf("generate after prune: %v", err)
	}
	if _, changedAgain, err := pruneConfig(spec, got); err != nil || changedAgain {
		t.Errorf("second prune: changed=%v err=%v", changedAgain, err)
	}
}

func inputNames(ds catalog.DataSource) string {
	var out []string
	for _, in := range ds.Inputs {
		s := in.Name
		if in.Echo != "" {
			s += ">" + in.Echo
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func fieldNames(fields []catalog.Field) string {
	var out []string
	for _, f := range fields {
		out = append(out, f.Name+":"+f.Type)
	}
	return strings.Join(out, " ")
}
