package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/catalog"
)

func answer(data string) string {
	return fmt.Sprintf(`{"200": {"content": {"application/json": {"schema": {"type": "object", "properties": {"status": {"type": "integer"}, "data": %s}}}}}}`, data)
}

func request(schema string) string {
	return fmt.Sprintf(`{"content": {"application/json": {"schema": %s}}}`, schema)
}

const ok = `{"200": {"description": "OK"}}`

var idParam = `[{"name": "id", "in": "path", "required": true, "schema": {"type": "integer"}}]`

// resourceSpec has one group of operations for every kind of resource, and
// some that fall short of one.
var resourceSpec = `{"paths": {
  "/keys": {
    "get": {"operationId": "getKeys", "responses": ` + answer(`{"type": "object", "properties": {
      "keys": {"type": "array", "items": {"type": "object", "properties": {"id": {"type": "integer"}, "name": {"type": "string"}, "fingerprint": {"type": "string"}}}},
      "places": {"type": "array", "items": {"type": "object", "properties": {"id": {"type": "integer"}}}}
    }}`) + `},
    "post": {"operationId": "postKeys", "summary": "Add a key",
      "requestBody": ` + request(`{"type": "object", "required": ["name"], "properties": {"name": {"type": "string"}, "password": {"type": "string"}}}`) + `,
      "responses": ` + answer(`{"type": "object", "properties": {"id": {"type": "integer"}, "secret": {"type": "string"}}}`) + `}
  },
  "/keys/{id}": {
    "delete": {"operationId": "deleteKeysById", "parameters": ` + idParam + `, "responses": ` + ok + `}
  },
  "/apps": {
    "post": {"operationId": "postApps",
      "requestBody": ` + request(`{"type": "object", "required": ["name", "profile"], "properties": {
        "name": {"type": "string"},
        "profile": {"type": "object", "required": ["first"], "properties": {"first": {"type": "string"}, "city": {"type": "string"}}}
      }}`) + `,
      "responses": ` + answer(`{"type": "object", "properties": {
        "app": {"type": "object", "properties": {"id": {"type": "integer"}}},
        "task": {"type": "object", "properties": {"id": {"type": "string"}}}
      }}`) + `}
  },
  "/apps/{id}": {
    "get": {"operationId": "getAppsById", "parameters": ` + idParam + `, "responses": ` + answer(`{"type": "object", "properties": {
      "app": {"type": "object", "properties": {"id": {"type": "integer"}, "name": {"type": "string"}, "url": {"type": "string"}}}
    }}`) + `},
    "put": {"operationId": "putAppsById", "parameters": ` + idParam + `,
      "requestBody": ` + request(`{"type": "object", "properties": {"name": {"type": "string"}, "profile": {"type": "object", "properties": {"city": {"type": "string"}}}}}`) + `,
      "responses": ` + ok + `},
    "delete": {"operationId": "deleteAppsById", "parameters": ` + idParam + `, "responses": ` + ok + `}
  },
  "/sites": {
    "get": {"operationId": "getSites", "responses": ` + answer(`{"type": "object", "properties": {"sites": {"type": "array", "items": {"type": "object"}}}}`) + `},
    "post": {"operationId": "postSites", "responses": ` + answer(`{"type": "object", "properties": {"task": {"type": "object", "properties": {"id": {"type": "string"}}}}}`) + `}
  },
  "/sites/{id}": {
    "delete": {"operationId": "deleteSitesById", "parameters": ` + idParam + `, "responses": ` + ok + `}
  },
  "/mailboxes": {
    "post": {"operationId": "postMailboxes",
      "requestBody": ` + request(`{"type": "object", "required": ["address", "password"], "properties": {"address": {"type": "string"}, "password": {"type": "string"}}}`) + `,
      "responses": ` + answer(`{"type": "object", "properties": {"mailbox": {"type": "object", "properties": {"address": {"type": "string"}, "usage_mb": {"type": "integer"}}}}}`) + `}
  },
  "/mailboxes/{address}": {
    "get": {"operationId": "getMailboxesByAddress", "parameters": [{"name": "address", "in": "path", "required": true, "schema": {"type": "string"}}],
      "responses": ` + answer(`{"type": "object", "properties": {"mailbox": {"type": "object", "properties": {"address": {"type": "string"}, "usage_mb": {"type": "integer"}}}}}`) + `},
    "put": {"operationId": "putMailboxesByAddress", "parameters": [{"name": "address", "in": "path", "required": true, "schema": {"type": "string"}}],
      "requestBody": ` + request(`{"type": "object", "properties": {"password": {"type": "string"}}}`) + `,
      "responses": ` + ok + `},
    "delete": {"operationId": "deleteMailboxesByAddress", "parameters": [{"name": "address", "in": "path", "required": true, "schema": {"type": "string"}}], "responses": ` + ok + `}
  },
  "/domains/{domain}": {
    "get": {"operationId": "getDomainsByDomain", "responses": ` + answer(`{"type": "object", "properties": {
      "is_locked": {"type": "boolean"}, "nameservers": {"type": "array", "items": {"type": "string"}}, "status": {"type": "string"},
      "forwarder": {"type": "object", "properties": {"url": {"type": "string"}}}
    }}`) + `},
    "put": {"operationId": "putDomainsByDomain", "summary": "Update domain",
      "requestBody": ` + request(`{"type": "object", "properties": {
        "is_locked": {"type": "boolean"}, "nameservers": {"type": "array", "items": {"type": "string"}},
        "forwarder": {"type": "object", "properties": {"url": {"type": "string"}, "enabled": {"type": "boolean"}}},
        "dnssec": {"type": "object", "properties": {"pubKey": {"type": "string"}, "protocol": {"type": "integer", "enum": [3]}}}
      }}`) + `,
      "responses": ` + ok + `},
    "delete": {"operationId": "deleteDomainsByDomain", "responses": ` + ok + `}
  },
  "/hosting/{id}/files/content": {
    "get": {"operationId": "getContent", "parameters": [
        {"name": "id", "in": "path", "required": true, "schema": {"type": "integer"}},
        {"name": "path", "in": "query", "required": true, "schema": {"type": "string"}}],
      "responses": ` + answer(`{"type": "object", "properties": {"content": {"type": "string"}, "path": {"type": "string"}, "size": {"type": "integer"}}}`) + `},
    "put": {"operationId": "putContent",
      "requestBody": ` + request(`{"type": "object", "required": ["content", "path"], "properties": {"content": {"type": "string"}, "path": {"type": "string"}}}`) + `,
      "responses": ` + ok + `}
  },
  "/projects/{id}/domain": {
    "get": {"operationId": "getProjectDomain", "parameters": ` + idParam + `, "responses": ` + answer(`{"type": "object", "properties": {"custom": {"type": "object", "properties": {"name": {"type": "string"}, "ok": {"type": "boolean"}}}}}`) + `},
    "put": {"operationId": "putProjectDomain", "requestBody": ` + request(`{"type": "object", "required": ["name"], "properties": {"name": {"type": "string"}}}`) + `, "responses": ` + ok + `},
    "delete": {"operationId": "deleteProjectDomain", "responses": ` + ok + `}
  },
  "/vps/{id}/firewall": {
    "get": {"operationId": "getFirewall", "responses": ` + ok + `},
    "put": {"operationId": "putFirewall", "requestBody": ` + request(`{"type": "object", "properties": {"enabled": {"type": "boolean"}}}`) + `, "responses": ` + ok + `}
  },
  "/domains/{domain}/dns": {
    "get": {"operationId": "getDns", "responses": ` + answer(`{"type": "object", "properties": {"domain": {"type": "string"},
      "records": {"type": "array", "items": {"type": "object", "properties": {"name": {"type": "string"}, "type": {"type": "string"}, "value": {"type": "string"}, "ttl": {"type": "integer"}}}}}}`) + `},
    "post": {"operationId": "postDns", "summary": "Add single DNS record",
      "requestBody": ` + request(`{"type": "object", "properties": {"record": {"type": "object", "required": ["name", "type", "value"], "properties": {"name": {"type": "string"}, "type": {"type": "string"}, "value": {"type": "string"}, "ttl": {"type": "integer"}}}}}`) + `, "responses": ` + ok + `},
    "patch": {"operationId": "patchDns",
      "requestBody": ` + request(`{"type": "object", "properties": {"record": {"type": "object", "properties": {"name": {"type": "string"}, "type": {"type": "string"}, "value": {"type": "string"}, "old_value": {"type": "string"}, "ttl": {"type": "integer"}}}}}`) + `, "responses": ` + ok + `},
    "put": {"operationId": "putDns", "requestBody": ` + request(`{"type": "object", "properties": {"records": {"type": "array", "items": {"type": "object"}}}}`) + `, "responses": ` + ok + `},
    "delete": {"operationId": "deleteDns",
      "requestBody": ` + request(`{"type": "object", "properties": {"record": {"type": "object", "properties": {"name": {"type": "string"}, "type": {"type": "string"}, "value": {"type": "string"}}}}}`) + `, "responses": ` + ok + `}
  },
  "/hosting/{id}/redirects": {
    "get": {"operationId": "getRedirects", "responses": ` + answer(`{"type": "object", "properties": {"redirects": {"type": "array", "items": {"type": "object", "properties": {"path": {"type": "string"}, "target": {"type": "string"}}}}}}`) + `},
    "post": {"operationId": "postRedirects", "requestBody": ` + request(`{"type": "object", "required": ["path", "target"], "properties": {"path": {"type": "string"}, "target": {"type": "string"}}}`) + `, "responses": ` + ok + `},
    "delete": {"operationId": "deleteRedirects", "parameters": [{"name": "path", "in": "query", "required": true, "schema": {"type": "string"}}], "responses": ` + ok + `}
  },
  "/hosting/{id}/ssh/keys": {
    "get": {"operationId": "getSshKeys", "responses": ` + answer(`{"type": "object", "properties": {"keys": {"type": "array", "items": {"type": "object", "properties": {"fingerprint": {"type": "string"}}}}}}`) + `},
    "post": {"operationId": "postSshKeys", "requestBody": ` + request(`{"type": "object", "properties": {"public_key": {"type": "string"}}}`) + `, "responses": ` + ok + `},
    "delete": {"operationId": "deleteSshKeys", "parameters": [{"name": "fingerprint", "in": "query", "required": true, "schema": {"type": "string"}}], "responses": ` + ok + `}
  }
}}`

// attrs lists the attributes of a resource with what happens to each:
// C create, U update, R read, c only in the answer of a create, ! required,
// I identity, and the field that takes the previous value.
func attrs(r catalog.Resource) string {
	var out []string
	for _, a := range r.Attributes {
		s := a.Name + ":"
		for _, f := range []struct {
			flag string
			on   bool
		}{{"C", a.Create}, {"U", a.Update}, {"R", a.Read}, {"c", a.Created}, {"!", a.Required}, {"I", a.Identity}} {
			if f.on {
				s += f.flag
			}
		}
		if a.Previous != "" {
			s += "<" + a.Previous
		}
		if len(a.UpdateOmits) > 0 {
			s += "-" + strings.Join(a.UpdateOmits, ",")
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func ops(r catalog.Resource) string {
	var out []string
	for _, op := range []*catalog.Operation{r.Create, r.Read, r.Update, r.Delete} {
		if op == nil {
			out = append(out, "-")
			continue
		}
		s := op.Method + " " + op.Path
		if op.Wrap != "" {
			s += " wrap=" + op.Wrap
		}
		if op.Query {
			s += " query"
		}
		if op.Answer != nil {
			s += " answer=" + strings.Join(op.Answer, ".")
		}
		if op.List != nil {
			s += " list=" + strings.Join(op.List, ".")
		}
		if op.Params != nil {
			s += " params=" + strings.Join(op.Params, ",")
		}
		out = append(out, s)
	}
	return strings.Join(out, " | ")
}

func TestResources(t *testing.T) {
	var spec map[string]any
	if err := json.Unmarshal([]byte(resourceSpec), &spec); err != nil {
		t.Fatal(err)
	}
	cfg := config{
		Skip:  map[string]string{"/hosting/{id}/redirects": "not now"},
		Rules: map[string]map[string][]string{"domain_dns_record": {"name": {"dns_name:domain"}}},
	}
	res, err := generate(spec, cfg)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]catalog.Resource{}
	var names []string
	for _, r := range res.catalog.Resources {
		got[r.Name] = r
		names = append(names, r.Name)
	}
	if want := "app domain domain_dns_record hosting_file_content key mailbox project_domain"; strings.Join(names, " ") != want {
		t.Fatalf("resources: got %s, want %s", strings.Join(names, " "), want)
	}

	tests := []struct {
		name, kind, ops, attrs, id, params string
	}{
		// The id is in data of the answer; the item is only in a list, and
		// that list is the one named after the path. Nothing can be updated.
		{"key", catalog.Item,
			"POST /keys | GET /keys list=data.keys | - | DELETE /keys/{id}",
			"fingerprint:R name:CR! password:C secret:c",
			"id integer data.id key=id", ""},
		// The id is in app of the answer, not in task. The update takes
		// part of profile.
		{"app", catalog.Item,
			"POST /apps | GET /apps/{id} answer=data.app | PUT /apps/{id} | DELETE /apps/{id}",
			"name:CUR! profile:CU!-first url:R",
			"id integer data.app.id key=", ""},
		// The request names the item itself; even when the create answer repeats
		// the identifier, it stays a required create-only attribute.
		{"mailbox", catalog.Item,
			"POST /mailboxes | GET /mailboxes/{address} answer=data.mailbox | PUT /mailboxes/{address} | DELETE /mailboxes/{address}",
			"address:CR! password:CU! usage_mb:R",
			"address string  key=", ""},
		// forwarder is written with a field that is not read, so it is only
		// written. The DELETE of an item cancels it and is not used.
		{"domain", catalog.Settings,
			"- | GET /domains/{domain} answer=data | PUT /domains/{domain} | -",
			"dnssec:CU forwarder:CU is_locked:CUR nameservers:CUR status:R",
			"", "domain"},
		// path is a parameter of the read and a field of the write.
		{"hosting_file_content", catalog.Settings,
			"- | GET /hosting/{id}/files/content answer=data | PUT /hosting/{id}/files/content params=path | -",
			"content:CUR! size:R",
			"", "id path"},
		// The read holds the settings in one object. The DELETE takes them away.
		{"project_domain", catalog.Settings,
			"- | GET /projects/{id}/domain answer=data.custom | PUT /projects/{id}/domain | DELETE /projects/{id}/domain",
			"name:CUR! ok:R",
			"", "id"},
		// The PATCH names the record as the POST does and is the update;
		// the PUT replaces all records and is not.
		{"domain_dns_record", catalog.Entry,
			"POST /domains/{domain}/dns wrap=record | GET /domains/{domain}/dns list=data.records | PATCH /domains/{domain}/dns wrap=record | DELETE /domains/{domain}/dns wrap=record",
			"name:CUR!I ttl:CUR type:CUR!I value:CUR!I<old_value",
			"", "domain"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := got[tt.name]
			if r.Kind != tt.kind {
				t.Errorf("kind: got %s, want %s", r.Kind, tt.kind)
			}
			if s := ops(r); s != tt.ops {
				t.Errorf("operations:\n got %s\nwant %s", s, tt.ops)
			}
			if s := attrs(r); s != tt.attrs {
				t.Errorf("attributes:\n got %s\nwant %s", s, tt.attrs)
			}
			id := ""
			if r.ID != nil {
				id = fmt.Sprintf("%s %s %s key=%s", r.ID.Name, r.ID.Type, strings.Join(r.ID.Answer, "."), r.ID.Key)
			}
			if id != tt.id {
				t.Errorf("id: got %q, want %q", id, tt.id)
			}
			var params []string
			for _, in := range r.Params {
				params = append(params, in.Name)
			}
			if s := strings.Join(params, " "); s != tt.params {
				t.Errorf("params: got %q, want %q", s, tt.params)
			}
		})
	}

	dns := got["domain_dns_record"]
	// name says which record it is and cannot change; value can, because
	// the update takes the old value.
	if dns.Attributes[0].Rules[0] != "dns_name:domain" || dns.Attributes[3].Immutable(&dns) || !dns.Attributes[0].Immutable(&dns) {
		t.Errorf("domain_dns_record: %+v", dns.Attributes)
	}
	if !strings.Contains(dns.Description, "Add single DNS record.") || !strings.Contains(dns.Description, "Import it with `domain/name/type/value`.") {
		t.Errorf("description: %s", dns.Description)
	}
	// protocol takes one value: it is sent, and is no attribute.
	for _, f := range got["domain"].Attributes[0].Fields {
		if f.Key == "protocol" && fmt.Sprint(f.Const) != "3" {
			t.Errorf("protocol: %+v", f)
		}
	}
	if d := got["domain"].Description; !strings.Contains(d, "Destroying the resource only stops managing it.") {
		t.Errorf("description: %s", d)
	}

	coverage := res.coverage()
	for _, want := range []string{
		"| POST | `/keys` | resource `mijnhost_key` |",
		"| GET | `/keys` | data source `mijnhost_keys` |",
		"| DELETE | `/domains/{domain}` | — |",
		"| PUT | `/domains/{domain}/dns` | — |",
		"| POST | `/sites` | — (no resource: the answer of POST /sites does not say which item was made) |",
		"| PUT | `/vps/{id}/firewall` | — (no resource: GET /vps/{id}/firewall has no description of the answer) |",
		"| POST | `/hosting/{id}/redirects` | — (no resource: not now) |",
		"| DELETE | `/hosting/{id}/ssh/keys` | — (no resource: DELETE /hosting/{id}/ssh/keys names the entry by fingerprint, which POST does not send) |",
	} {
		if !strings.Contains(coverage, want) {
			t.Errorf("coverage misses %q:\n%s", want, coverage)
		}
	}
}
