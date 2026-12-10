package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	resource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/catalog"
	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/mijnhost"
)

// TestDataSourceSchemas checks every data source of the provider, generated
// and hand-written: a schema OpenTofu accepts and a name of its own.
func TestDataSourceSchemas(t *testing.T) {
	ctx := context.Background()
	names := map[string]bool{}
	for _, f := range New("test")().DataSources(ctx) {
		d := f()
		var meta datasource.MetadataResponse
		d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "mijnhost"}, &meta)
		if names[meta.TypeName] {
			t.Errorf("%s is registered twice", meta.TypeName)
		}
		names[meta.TypeName] = true

		var s datasource.SchemaResponse
		d.Schema(ctx, datasource.SchemaRequest{}, &s)
		if diags := s.Schema.ValidateImplementation(ctx); diags.HasError() {
			t.Errorf("%s: %v", meta.TypeName, diags)
		}
		if s.Schema.MarkdownDescription == "" {
			t.Errorf("%s has no description", meta.TypeName)
		}
	}
	if len(generated.DataSources) < 100 {
		t.Errorf("the catalog has %d data sources; is internal/provider/catalog.gen.json complete?", len(generated.DataSources))
	}
}

// How the fake API fills in an answer.
const (
	asDescribed = iota // every value has the type the description gives
	loosely            // every value has another type that can still be read
	wrongly            // every value has a type that cannot be read
)

// sample returns a value for n as the API could send it.
func sample(n *catalog.Node, how int) any {
	switch n.Type {
	case catalog.Object:
		if how == wrongly {
			return "x"
		}
		m := map[string]any{}
		for _, f := range n.Fields {
			m[f.Key] = sample(&f.Node, how)
		}
		return m
	case catalog.List:
		if how == wrongly {
			return "x"
		}
		return []any{sample(n.Elem, how), sample(n.Elem, how)}
	case catalog.Map:
		if how == wrongly {
			return "x"
		}
		return map[string]any{"a": sample(n.Elem, how)}
	case catalog.JSON:
		return map[string]any{"k": []any{1, "x"}}
	}
	return map[string][3]any{
		catalog.String:  {"text", 12, map[string]any{"a": 1}},
		catalog.Integer: {7, "7", "abc"},
		catalog.Number:  {1.5, "1.5", []any{1}},
		catalog.Boolean: {true, 1, "maybe"},
	}[n.Type][how]
}

// TestGeneratedDataSourcesRead reads every generated data source from a fake
// API that answers as the description says, with other types that can be
// read, and with types that cannot.
func TestGeneratedDataSourcesRead(t *testing.T) {
	var answer any
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.EscapedPath() + "?" + r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(srv.Close)
	client, err := mijnhost.New(mijnhost.Config{Token: testToken, BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}

	inputValue := map[string]attr.Value{
		catalog.String:  types.StringValue("a b/c"),
		catalog.Integer: types.Int64Value(7),
		catalog.Number:  types.Float64Value(1.5),
		catalog.Boolean: types.BoolValue(true),
	}

	for _, def := range generated.DataSources {
		d := &generatedDataSource{def: def, client: client}
		for how, name := range []string{"as described", "loosely", "wrongly"} {
			for _, optional := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%s/optional=%v", def.Name, name, optional), func(t *testing.T) {
					fields := map[string]any{}
					for _, f := range def.Attributes {
						fields[f.Key] = sample(&f.Node, how)
					}
					config := map[string]attr.Value{}
					for _, in := range def.Inputs {
						config[in.Name] = nullOf(inputType(in))
						if in.Required || optional {
							config[in.Name] = inputValue[in.Type]
						}
						if in.Echo != "" {
							fields[in.Echo] = sample(&catalog.Node{Type: in.Type}, how)
						}
					}
					answer = map[string]any{"status": 200, "status_description": "OK"}
					for k, v := range fields {
						answer.(map[string]any)[k] = v
					}
					if def.Flatten != "" {
						answer = map[string]any{"status": 200, "status_description": "OK", def.Flatten: fields}
					}

					state, diags := d.read(context.Background(), config)
					if diags.HasError() {
						t.Fatalf("read: %v", diags)
					}
					if strings.ContainsAny(asked, "{} ") || strings.Contains(asked, "a b/c") {
						t.Errorf("asked for %s", asked)
					}

					var nulls []string
					findNulls(state, def.Name, &nulls)
					warned := diags.WarningsCount() > 0
					bodyOnly := len(def.Attributes) == 1 && def.Attributes[0].Type == catalog.Body
					if how == wrongly {
						if !warned && !bodyOnly && hasTyped(def) {
							t.Errorf("no warning for an answer that cannot be read")
						}
						return
					}
					if warned {
						t.Errorf("warning: %v", diags)
					}
					for _, n := range nulls {
						// An optional input without a value of the API stays empty.
						if !optional && isPlainInput(def, n) {
							continue
						}
						t.Errorf("%s is null", n)
					}
				})
			}
		}
	}
}

// hasTyped reports whether def has a value that can be sent wrongly: JSON
// text takes anything.
func hasTyped(def catalog.DataSource) bool {
	for _, f := range def.Attributes {
		if f.Type != catalog.JSON && f.Type != catalog.Body {
			return true
		}
	}
	for _, in := range def.Inputs {
		if in.Echo != "" {
			return true
		}
	}
	return false
}

func isPlainInput(def catalog.DataSource, where string) bool {
	for _, in := range def.Inputs {
		if where == def.Name+"."+in.Name {
			return in.Echo == ""
		}
	}
	return false
}

// findNulls lists the null values in v.
func findNulls(v attr.Value, where string, out *[]string) {
	if v.IsNull() {
		*out = append(*out, where)
		return
	}
	switch v := v.(type) {
	case types.Object:
		for k, a := range v.Attributes() {
			findNulls(a, where+"."+k, out)
		}
	case types.List:
		for i, e := range v.Elements() {
			findNulls(e, fmt.Sprintf("%s[%d]", where, i), out)
		}
	case types.Map:
		for k, e := range v.Elements() {
			findNulls(e, where+"."+k, out)
		}
	}
}

func TestConverter(t *testing.T) {
	node := func(typ string) *catalog.Node { return &catalog.Node{Type: typ} }
	object := &catalog.Node{Type: catalog.Object, Fields: []catalog.Field{{Name: "pub_key", Key: "pubKey", Node: *node(catalog.String)}}}
	objectType := fieldTypes(object.Fields)
	list := &catalog.Node{Type: catalog.List, Elem: node(catalog.Integer)}

	tests := []struct {
		name    string
		node    *catalog.Node
		json    string
		want    attr.Value
		problem bool
	}{
		{"text", node(catalog.String), `"a"`, types.StringValue("a"), false},
		{"text sent as a number", node(catalog.String), `257`, types.StringValue("257"), false},
		{"text sent as a boolean", node(catalog.String), `true`, types.StringValue("true"), false},
		{"text sent as a list", node(catalog.String), `["a"]`, types.StringNull(), true},
		{"whole number", node(catalog.Integer), `13`, types.Int64Value(13), false},
		{"whole number in text", node(catalog.Integer), `" 13 "`, types.Int64Value(13), false},
		{"whole number with .0", node(catalog.Integer), `13.0`, types.Int64Value(13), false},
		{"whole number sent as a boolean", node(catalog.Integer), `true`, types.Int64Value(1), false},
		{"whole number sent as empty text", node(catalog.Integer), `""`, types.Int64Null(), false},
		{"whole number with a fraction", node(catalog.Integer), `1.5`, types.Int64Null(), true},
		{"whole number sent as words", node(catalog.Integer), `"many"`, types.Int64Null(), true},
		{"number in text", node(catalog.Number), `"9.95"`, types.Float64Value(9.95), false},
		{"boolean sent as 1", node(catalog.Boolean), `1`, types.BoolValue(true), false},
		{"boolean sent as 0 in text", node(catalog.Boolean), `"0"`, types.BoolValue(false), false},
		{"boolean sent as words", node(catalog.Boolean), `"maybe"`, types.BoolNull(), true},
		{"null", node(catalog.Boolean), `null`, types.BoolNull(), false},
		{"JSON text", node(catalog.JSON), `{"b": [1, "x"], "a": 1.50}`, types.StringValue(`{"a":1.50,"b":[1,"x"]}`), false},
		{"object", object, `{"pubKey": "abc", "more": 1}`, types.ObjectValueMust(objectType, map[string]attr.Value{"pub_key": types.StringValue("abc")}), false},
		{"object with a field left out", object, `{}`, types.ObjectValueMust(objectType, map[string]attr.Value{"pub_key": types.StringNull()}), false},
		{"object sent as an empty list", object, `[]`, types.ObjectNull(objectType), false},
		{"object sent as a list", object, `[1]`, types.ObjectNull(objectType), true},
		{"list", list, `[1, "2"]`, types.ListValueMust(types.Int64Type, []attr.Value{types.Int64Value(1), types.Int64Value(2)}), false},
		{"list with keys", list, `{"3": 30, "1": 10}`, types.ListValueMust(types.Int64Type, []attr.Value{types.Int64Value(10), types.Int64Value(30)}), false},
		{"list sent as text", list, `"x"`, types.ListNull(types.Int64Type), true},
		{"map sent as an empty list", &catalog.Node{Type: catalog.Map, Elem: node(catalog.String)}, `[]`, types.MapValueMust(types.StringType, map[string]attr.Value{}), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dec := json.NewDecoder(strings.NewReader(tt.json))
			dec.UseNumber()
			var v any
			if err := dec.Decode(&v); err != nil {
				t.Fatal(err)
			}
			c := &converter{}
			got := c.value(tt.node, v, "data.field")
			if !got.Equal(tt.want) {
				t.Errorf("got %s, want %s", got, tt.want)
			}
			if (len(c.problems) > 0) != tt.problem {
				t.Errorf("problems: %v", c.problems)
			}
		})
	}
}

// A problem names the kind of value and never the value: it may be a secret.
func TestConverterProblemHidesValue(t *testing.T) {
	c := &converter{}
	c.value(&catalog.Node{Type: catalog.Integer}, "hunter2", "data.password")
	if len(c.problems) != 1 || strings.Contains(c.problems[0], "hunter2") {
		t.Errorf("problems: %v", c.problems)
	}
}

// TestGeneratedDataSource runs real plans with generated data sources.
func TestGeneratedDataSource(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Header.Get("Authorization") != "Bearer "+testToken:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"status": 401, "status_description": "Invalid token"}`))
		case r.URL.Path == "/domains/dns-templates/3":
			// ttl as text and default as a number, which the description
			// has as a whole number and a boolean.
			_, _ = w.Write([]byte(`{"status": 200, "status_description": "OK", "data": {"id": 3, "alias": "web", "default": 1,
				"records": [{"type": "A", "name": "@", "value": "192.0.2.1", "ttl": "3600"}, {"type": "MX", "name": "@", "value": "mail.example.nl.", "ttl": 300, "priority": 10}]}}`))
		case r.URL.Path == "/hosting/7/files":
			_, _ = w.Write([]byte(`{"status": 200, "status_description": "OK", "data": {"path": "/domains", "limit": 100, "offset": 0, "total": 0, "entries": []}}`))
		case r.URL.Path == "/vps/7/firewall":
			_, _ = w.Write([]byte(`{"status": 200, "data": {"rules": [{"port": 22}]}}` + "\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"status": 404, "status_description": "Template not found"}`))
		}
	}))
	t.Cleanup(srv.Close)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(srv.URL) + `
data "mijnhost_domain_dns_template" "web" {
  id = 3
}

data "mijnhost_hosting_files" "all" {
  id   = 7
  path = "/domains"
}

data "mijnhost_vps_firewall" "fw" {
  id = 7
}

output "ssh" {
  value = jsondecode(data.mijnhost_vps_firewall.fw.json).data.rules[0].port
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.mijnhost_domain_dns_template.web", "alias", "web"),
					resource.TestCheckResourceAttr("data.mijnhost_domain_dns_template.web", "default", "true"),
					resource.TestCheckResourceAttr("data.mijnhost_domain_dns_template.web", "records.#", "2"),
					resource.TestCheckResourceAttr("data.mijnhost_domain_dns_template.web", "records.0.ttl", "3600"),
					resource.TestCheckResourceAttr("data.mijnhost_domain_dns_template.web", "records.1.priority", "10"),
					resource.TestCheckNoResourceAttr("data.mijnhost_domain_dns_template.web", "records.0.priority"),
					// path is set here; limit takes the value the API used.
					resource.TestCheckResourceAttr("data.mijnhost_hosting_files.all", "path", "/domains"),
					resource.TestCheckResourceAttr("data.mijnhost_hosting_files.all", "limit", "100"),
					resource.TestCheckResourceAttr("data.mijnhost_hosting_files.all", "entries.#", "0"),
					resource.TestCheckOutput("ssh", "22"),
					func(*terraform.State) error {
						for _, a := range asked {
							if a == "/hosting/7/files?path=%2Fdomains" {
								return nil
							}
						}
						return fmt.Errorf("asked for %v", asked)
					},
				),
			},
			{
				Config:      providerBlock(srv.URL) + `data "mijnhost_domain_dns_template" "gone" { id = 4 }`,
				ExpectError: regexp.MustCompile(`404 Template not found`),
			},
		},
	})
}
