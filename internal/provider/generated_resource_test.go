package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/catalog"
)

// fakeThings is a small API with one collection of each kind the generated
// resources know: items with a path of their own (DNS templates and
// contacts), items that are only in a list (SSH keys) and settings (HTTPS
// of a domain on a hosting package).
type fakeThings struct {
	mu        sync.Mutex
	next      int
	templates map[int]map[string]any
	contacts  map[int]map[string]any
	keys      []map[string]any
	https     bool
	calls     []string
	bodies    []map[string]any
}

func newFakeThings(t *testing.T) (*fakeThings, string) {
	t.Helper()
	f := &fakeThings{next: 40, templates: map[int]map[string]any{}, contacts: map[int]map[string]any{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func (f *fakeThings) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	var body map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	if r.Method != http.MethodGet {
		f.bodies = append(f.bodies, body)
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	id := 0
	if len(parts) == 3 {
		id, _ = strconv.Atoi(parts[2])
	}
	collection := strings.Join(parts[:min(2, len(parts))], "/")
	item := len(parts) == 3

	switch {
	case collection == "domains/dns-templates" || collection == "domains/contacts":
		store := f.templates
		if collection == "domains/contacts" {
			store = f.contacts
		}
		switch {
		case !item && r.Method == http.MethodPost:
			f.next++
			store[f.next] = body
			reply(w, http.StatusOK, map[string]any{"id": f.next})
		case item && store[id] == nil:
			reply(w, http.StatusNotFound, nil)
		case item && r.Method == http.MethodGet:
			out := map[string]any{"id": id}
			for k, v := range store[id] {
				out[k] = v
			}
			if profile, ok := out["profile"].(map[string]any); ok {
				// A contact is read as one flat object.
				delete(out, "profile")
				out["alias"] = out["name"]
				for k, v := range profile {
					out[k] = v
				}
			}
			reply(w, http.StatusOK, out)
		case item && r.Method == http.MethodPut:
			for k, v := range body {
				if sub, ok := v.(map[string]any); ok && store[id][k] != nil {
					for sk, sv := range sub {
						store[id][k].(map[string]any)[sk] = sv
					}
					continue
				}
				store[id][k] = v
			}
			reply(w, http.StatusOK, nil)
		case item && r.Method == http.MethodDelete:
			delete(store, id)
			reply(w, http.StatusOK, nil)
		default:
			reply(w, http.StatusMethodNotAllowed, nil)
		}

	case collection == "vps/ssh-keys":
		switch {
		case !item && r.Method == http.MethodGet:
			keys := f.keys
			if keys == nil {
				keys = []map[string]any{}
			}
			reply(w, http.StatusOK, map[string]any{"ssh_keys": keys})
		case !item && r.Method == http.MethodPost:
			f.next++
			// The id comes back as text here; the description has a number.
			f.keys = append(f.keys, map[string]any{"id": f.next, "name": body["name"], "public_key": body["public_key"], "fingerprint": "SHA256:test", "type": "ed25519"})
			reply(w, http.StatusOK, map[string]any{"id": strconv.Itoa(f.next), "fingerprint": "SHA256:test"})
		case item && r.Method == http.MethodDelete:
			kept := f.keys[:0]
			for _, k := range f.keys {
				if k["id"] != id {
					kept = append(kept, k)
				}
			}
			if len(kept) == len(f.keys) {
				reply(w, http.StatusNotFound, nil)
				return
			}
			f.keys = kept
			reply(w, http.StatusOK, nil)
		default:
			reply(w, http.StatusMethodNotAllowed, nil)
		}

	case r.URL.Path == "/hosting/7/domains/example.nl/https":
		if r.Method == http.MethodPut {
			f.https, _ = body["force_https"].(bool)
		}
		reply(w, http.StatusOK, map[string]any{"force_https": f.https})

	default:
		reply(w, http.StatusNotFound, nil)
	}
}

func (f *fakeThings) count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func action(addr string, a plancheck.ResourceActionType) tfresource.ConfigPlanChecks {
	return tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, a)}}
}

// An item with a path of its own: created with a POST, read and updated at
// its path, with a list of objects as an attribute.
func TestItemResource(t *testing.T) {
	api, url := newFakeThings(t)
	const addr = "mijnhost_domain_dns_template.web"
	config := func(alias, ttl string) string {
		return providerBlock(url) + `
resource "mijnhost_domain_dns_template" "web" {
  alias   = "` + alias + `"
  default = false
  records = [
    { type = "A", name = "@", value = "192.0.2.1", ttl = ` + ttl + ` },
    { type = "MX", name = "@", value = "mail.example.nl.", priority = 10 },
  ]
}
`
	}
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []tfresource.TestStep{
			{
				Config: config("web", "3600"),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(addr, "id", "41"),
					tfresource.TestCheckResourceAttr(addr, "records.1.priority", "10"),
					tfresource.TestCheckNoResourceAttr(addr, "records.0.priority"),
				),
			},
			{Config: config("web", "3600"), PlanOnly: true},
			{
				Config:           config("website", "300"),
				ConfigPlanChecks: action(addr, plancheck.ResourceActionUpdate),
				Check: func(*terraform.State) error {
					api.mu.Lock()
					defer api.mu.Unlock()
					if api.templates[41]["alias"] != "website" {
						return fmt.Errorf("template: %v", api.templates[41])
					}
					return nil
				},
			},
			{
				// Something changes a record outside OpenTofu.
				PreConfig: func() {
					api.mu.Lock()
					api.templates[41]["records"].([]any)[0].(map[string]any)["value"] = "192.0.2.99"
					api.mu.Unlock()
				},
				Config:           config("website", "300"),
				ConfigPlanChecks: action(addr, plancheck.ResourceActionUpdate),
			},
			{ResourceName: addr, ImportState: true, ImportStateId: "41", ImportStateVerify: true},
			{
				// Deleted outside OpenTofu: it is made again.
				PreConfig: func() {
					api.mu.Lock()
					delete(api.templates, 41)
					api.mu.Unlock()
				},
				Config:           config("website", "300"),
				ConfigPlanChecks: action(addr, plancheck.ResourceActionCreate),
				Check:            tfresource.TestCheckResourceAttr(addr, "id", "42"),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if len(api.templates) != 0 {
				return fmt.Errorf("templates left: %v", api.templates)
			}
			return nil
		},
	})
}

// An item that is only in the list of its collection, and that the API
// cannot change.
func TestListItemResource(t *testing.T) {
	api, url := newFakeThings(t)
	const addr = "mijnhost_vps_ssh_key.me"
	config := func(name string) string {
		return providerBlock(url) + `
resource "mijnhost_vps_ssh_key" "me" {
  name       = "` + name + `"
  public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGJ5dGVzYnl0ZXNieXRlc2J5dGVzYnl0ZXNieXRlc2J5 test"
}
`
	}
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []tfresource.TestStep{
			{
				Config: config("laptop"),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(addr, "id", "41"),
					tfresource.TestCheckResourceAttr(addr, "fingerprint", "SHA256:test"),
				),
			},
			{Config: config("laptop"), PlanOnly: true},
			{
				Config:           config("desktop"),
				ConfigPlanChecks: action(addr, plancheck.ResourceActionDestroyBeforeCreate),
				Check:            tfresource.TestCheckResourceAttr(addr, "id", "42"),
			},
			{ResourceName: addr, ImportState: true, ImportStateId: "42", ImportStateVerify: true},
		},
		CheckDestroy: func(*terraform.State) error {
			if len(api.keys) != 0 {
				return fmt.Errorf("keys left: %v", api.keys)
			}
			return nil
		},
	})
}

// Settings exist already: the resource writes them, and destroying it
// leaves them as they are.
func TestSettingsResource(t *testing.T) {
	api, url := newFakeThings(t)
	const addr = "mijnhost_hosting_domain_https.this"
	config := func(force bool) string {
		return providerBlock(url) + fmt.Sprintf(`
resource "mijnhost_hosting_domain_https" "this" {
  id          = 7
  domain      = "example.nl"
  force_https = %v
}
`, force)
	}
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []tfresource.TestStep{
			{Config: config(true), Check: tfresource.TestCheckResourceAttr(addr, "force_https", "true")},
			{
				PreConfig: func() {
					api.mu.Lock()
					api.https = false
					api.mu.Unlock()
				},
				Config:           config(true),
				ConfigPlanChecks: action(addr, plancheck.ResourceActionUpdate),
			},
			{
				ResourceName: addr, ImportState: true, ImportStateId: "example.nl/7", ImportStateVerify: true,
				ImportStateVerifyIdentifierAttribute: "domain",
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if !api.https || api.count("DELETE") != 0 {
				return fmt.Errorf("https %v after %v", api.https, api.calls)
			}
			return nil
		},
	})
}

// The update of a contact takes part of the profile. A change of another
// part needs a new contact.
func TestResourcePartlyUpdatable(t *testing.T) {
	api, url := newFakeThings(t)
	const addr = "mijnhost_domain_contact.me"
	config := func(firstname, city string) string {
		return providerBlock(url) + `
resource "mijnhost_domain_contact" "me" {
  name = "me"
  profile = {
    firstname     = "` + firstname + `"
    lastname      = "Example"
    email         = "me@example.nl"
    street        = "Voorbeeldstraat"
    street_number = "1"
    zipcode       = "1234 AB"
    city          = "` + city + `"
    country       = "NL"
    phone_country = "31"
    phone_area    = "20"
    phone_number  = "1234567"
    defaults      = { admin = true, billing = true, owner = true, reseller = false, tech = true }
  }
}
`
	}
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []tfresource.TestStep{
			{
				Config: config("Sam", "Amsterdam"),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(addr, "id", "41"),
					tfresource.TestCheckResourceAttr(addr, "city", "Amsterdam"),
				),
			},
			{
				Config:           config("Sam", "Utrecht"),
				ConfigPlanChecks: action(addr, plancheck.ResourceActionUpdate),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(addr, "id", "41"),
					tfresource.TestCheckResourceAttr(addr, "city", "Utrecht"),
					func(*terraform.State) error {
						api.mu.Lock()
						defer api.mu.Unlock()
						sent, _ := api.bodies[len(api.bodies)-1]["profile"].(map[string]any)
						if _, has := sent["firstname"]; has || sent["city"] != "Utrecht" {
							return fmt.Errorf("the update sent %v", sent)
						}
						return nil
					},
				),
			},
			{
				Config:           config("Alex", "Utrecht"),
				ConfigPlanChecks: action(addr, plancheck.ResourceActionDestroyBeforeCreate),
				Check:            tfresource.TestCheckResourceAttr(addr, "id", "42"),
			},
		},
	})
}

func TestEquivalent(t *testing.T) {
	text := &catalog.Node{Type: catalog.String}
	names := &catalog.Node{Type: catalog.List, Elem: text}
	record := &catalog.Node{Type: catalog.Object, Fields: []catalog.Field{
		{Name: "name", Key: "name", Node: *text},
		{Name: "ttl", Key: "ttl", Node: catalog.Node{Type: catalog.Integer}},
	}}
	recordType := fieldTypes(record.Fields)
	obj := func(name string, ttl attr.Value) attr.Value {
		return types.ObjectValueMust(recordType, map[string]attr.Value{"name": types.StringValue(name), "ttl": ttl})
	}
	list := func(s ...string) attr.Value {
		elems := make([]attr.Value, len(s))
		for i := range s {
			elems[i] = types.StringValue(s[i])
		}
		return types.ListValueMust(types.StringType, elems)
	}
	values := map[string]attr.Value{"domain": types.StringValue("Example.nl")}

	tests := []struct {
		name     string
		node     *catalog.Node
		rules    []string
		set, got attr.Value
		want     bool
	}{
		{"same text", text, nil, types.StringValue("a"), types.StringValue("a"), true},
		{"other text", text, nil, types.StringValue("a"), types.StringValue("A"), false},
		{"other case", text, []string{"ignore_case"}, types.StringValue("a"), types.StringValue("A"), true},
		{"not set", text, nil, types.StringNull(), types.StringValue("a"), true},
		{"set, but the API has nothing", text, nil, types.StringValue("a"), types.StringNull(), false},
		{"short DNS name", text, []string{"dns_name:domain"}, types.StringValue("www"), types.StringValue("www.example.nl."), true},
		{"the domain itself", text, []string{"dns_name:domain"}, types.StringValue("@"), types.StringValue("example.nl."), true},
		{"another DNS name", text, []string{"dns_name:domain"}, types.StringValue("www"), types.StringValue("web.example.nl."), false},
		{"list in order", names, nil, list("a", "b"), list("a", "b"), true},
		{"list in another order", names, nil, list("a", "b"), list("b", "a"), false},
		{"set in another order", names, []string{"set", "hostname"}, list("NS1.example.net.", "ns2.example.net"), list("ns2.example.net", "ns1.example.net"), true},
		{"set with another member", names, []string{"set"}, list("a", "b"), list("a", "c"), false},
		{"set with one more", names, []string{"set"}, list("a"), list("a", "b"), false},
		{"object with a field the API filled in", record, nil, obj("a", types.Int64Null()), obj("a", types.Int64Value(3600)), true},
		{"object with another value", record, nil, obj("a", types.Int64Value(300)), obj("a", types.Int64Value(3600)), false},
		{"JSON text in another layout", &catalog.Node{Type: catalog.JSON}, nil, types.StringValue(`{"a": 1, "b": [true]}`), types.StringValue(`{"b":[true],"a":1}`), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := equivalent(tt.node, parseRules(tt.rules), tt.set, tt.got, values); got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestToJSON(t *testing.T) {
	node := &catalog.Node{Type: catalog.Object, Fields: []catalog.Field{
		{Name: "pub_key", Key: "pubKey", Node: catalog.Node{Type: catalog.String}},
		{Name: "flags", Key: "flags", Node: catalog.Node{Type: catalog.Integer}},
		{Name: "protocol", Key: "protocol", Const: 3, Node: catalog.Node{Type: catalog.Integer}},
		{Name: "extra", Key: "extra", Node: catalog.Node{Type: catalog.JSON}},
		{Name: "tags", Key: "tags", Node: catalog.Node{Type: catalog.List, Elem: &catalog.Node{Type: catalog.String}}},
	}}
	value := types.ObjectValueMust(fieldTypes(node.Fields), map[string]attr.Value{
		"pub_key": types.StringValue("abc"),
		"flags":   types.Int64Null(),
		"extra":   types.StringValue(`{"a": [1, 2]}`),
		"tags":    types.ListValueMust(types.StringType, []attr.Value{types.StringValue("x")}),
	})
	var diags diag.Diagnostics
	got, err := json.Marshal(toJSON(node, value, &diags))
	if err != nil || diags.HasError() {
		t.Fatal(err, diags)
	}
	// flags is not set and is left out; protocol has one value and is sent.
	if want := `{"extra":{"a":[1,2]},"protocol":3,"pubKey":"abc","tags":["x"]}`; string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}

	toJSON(&catalog.Node{Type: catalog.JSON}, types.StringValue("not json"), &diags)
	if !diags.HasError() {
		t.Error("text that is no JSON should be an error")
	}
}

func TestFQDN(t *testing.T) {
	for _, tt := range [][3]string{
		{"@", "example.nl", "example.nl."},
		{"", "example.nl", "example.nl."},
		{"www", "example.nl", "www.example.nl."},
		{"WWW.Example.nl", "example.NL.", "www.example.nl."},
		{"www.example.nl.", "example.nl", "www.example.nl."},
		{"example.nl", "example.nl", "example.nl."},
		{"_dmarc", "example.nl", "_dmarc.example.nl."},
		{"other.example.com.", "example.nl", "other.example.com."},
	} {
		if got := fqdn(tt[0], tt[1]); got != tt[2] {
			t.Errorf("fqdn(%q, %q) = %q, want %q", tt[0], tt[1], got, tt[2])
		}
	}
}

// TestGeneratedResources puts every generated resource through what it does
// with values, without an API: the requests it builds and the state it makes
// from an answer that is as the description says, has other types that can be
// read, or has types that cannot.
func TestGeneratedResources(t *testing.T) {
	typed := func(n *catalog.Node, how int) attr.Value {
		raw, err := json.Marshal(sample(n, how))
		if err != nil {
			t.Fatal(err)
		}
		v, err := decodeJSON(raw)
		if err != nil {
			t.Fatal(err)
		}
		return (&converter{}).value(n, v, "")
	}
	for i := range generated.Resources {
		def := &generated.Resources[i]
		r := &generatedResource{def: def}
		t.Run(def.Name, func(t *testing.T) {
			// Names: nothing is two things at once.
			names := map[string]bool{}
			for _, in := range def.Params {
				if names[in.Name] {
					t.Errorf("parameter %s is there twice", in.Name)
				}
				names[in.Name] = true
			}
			attrs := map[string]*catalog.Attribute{}
			for j := range def.Attributes {
				a := &def.Attributes[j]
				if names[a.Name] {
					t.Errorf("%s is an attribute and something else", a.Name)
				}
				names[a.Name], attrs[a.Name] = true, a
			}
			if id := def.ID; id != nil {
				a := attrs[id.Name]
				switch {
				case id.Answer != nil && a != nil:
					t.Errorf("%s is set by the API and is an attribute", id.Name)
				case id.Answer == nil && (a == nil || !a.Create || !a.Required || a.Type != id.Type):
					t.Errorf("%s names the item, so it must be a required attribute of the create: %+v", id.Name, a)
				}
			}
			if (def.Kind == catalog.Settings) != (def.Create == nil) || def.Read == nil {
				t.Errorf("operations do not fit the kind %s", def.Kind)
			}

			// Requests.
			plan := map[string]attr.Value{}
			for _, in := range def.Params {
				plan[in.Name] = typed(&catalog.Node{Type: in.Type}, asDescribed)
			}
			if id := def.ID; id != nil {
				plan[id.Name] = typed(&catalog.Node{Type: id.Type}, asDescribed)
			}
			for _, a := range def.Attributes {
				plan[a.Name] = typed(&a.Node, asDescribed)
			}
			var diags diag.Diagnostics
			for _, op := range []*catalog.Operation{def.Create, def.Update} {
				if op == nil {
					continue
				}
				body := r.body(op, plan, plan, &diags)
				raw, err := json.Marshal(body)
				if err != nil || diags.HasError() {
					t.Fatalf("%s: %v %v", op.Method, err, diags)
				}
				if strings.Contains(r.path(op.Path, plan), "{") {
					t.Errorf("%s %s has a parameter left", op.Method, r.path(op.Path, plan))
				}
				for _, a := range def.Attributes {
					sends := (op == def.Create && a.Create) || (op == def.Update && a.Update)
					if sends != strings.Contains(string(raw), `"`+a.Key+`":`) && sends {
						t.Errorf("%s does not send %s: %s", op.Method, a.Key, raw)
					}
				}
			}

			// State.
			for how, name := range []string{"as described", "loosely", "wrongly"} {
				api := map[string]any{}
				for _, a := range def.Attributes {
					raw, _ := json.Marshal(sample(&a.Node, how))
					api[a.Key], _ = decodeJSON(raw)
				}
				for _, written := range []bool{true, false} {
					var diags diag.Diagnostics
					state := r.state(plan, plan, api, api, written, &diags)
					if diags.HasError() {
						t.Fatalf("%s: %v", name, diags)
					}
					if how == wrongly {
						continue
					}
					if diags.WarningsCount() > 0 {
						t.Errorf("%s: %v", name, diags)
					}
					// What is set stays as it is written, unless a refresh
					// finds another value, and nothing is lost.
					for _, a := range def.Attributes {
						got := state.Attributes()[a.Name]
						if (a.Create || a.Update) && (written || how == asDescribed) && !got.Equal(plan[a.Name]) {
							t.Errorf("%s: %s changed from %s to %s", name, a.Name, plan[a.Name], got)
						}
						if got.IsNull() {
							t.Errorf("%s: %s is null", name, a.Name)
						}
					}
				}
			}
		})
	}
}
