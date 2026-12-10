package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

var factories = map[string]func() (tfprotov6.ProviderServer, error){
	"mijnhost": providerserver.NewProtocol6WithError(New("test")()),
}

func providerBlock(url string) string {
	return fmt.Sprintf(`
provider "mijnhost" {
  token    = %q
  base_url = %q
}
`, testToken, url)
}

// TestResourceSchemas checks every resource of the provider: a schema
// OpenTofu accepts, a name of its own and rules that exist.
func TestResourceSchemas(t *testing.T) {
	ctx := context.Background()
	names := map[string]bool{}
	for _, f := range New("test")().Resources(ctx) {
		r := f()
		var meta resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "mijnhost"}, &meta)
		if names[meta.TypeName] {
			t.Errorf("%s is registered twice", meta.TypeName)
		}
		names[meta.TypeName] = true

		var s resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &s)
		if diags := s.Schema.ValidateImplementation(ctx); diags.HasError() {
			t.Errorf("%s: %v", meta.TypeName, diags)
		}
		if s.Schema.MarkdownDescription == "" {
			t.Errorf("%s has no description", meta.TypeName)
		}
	}
	for _, def := range generated.Resources {
		attrs := map[string]bool{}
		for _, in := range def.Params {
			attrs[in.Name] = true
		}
		for _, a := range def.Attributes {
			attrs[a.Name] = true
		}
		for _, a := range def.Attributes {
			for _, r := range parseRules(a.Rules) {
				if !ruleNames[r.name] {
					t.Errorf("%s.%s: there is no rule %q", def.Name, a.Name, r.name)
				}
				if r.arg != "" && !attrs[r.arg] {
					t.Errorf("%s.%s: rule %s names %q, which is not an attribute", def.Name, a.Name, r.name, r.arg)
				}
			}
		}
	}
	for _, want := range []string{"mijnhost_domain", "mijnhost_domain_dns_record"} {
		if !names[want] {
			t.Errorf("there is no resource %s", want)
		}
	}
}

func recordConfig(url, label, name, typ, value string, ttl int) string {
	return providerBlock(url) + fmt.Sprintf(`
resource "mijnhost_domain_dns_record" %q {
  domain = "example.nl"
  name   = %q
  type   = %q
  value  = %q
  ttl    = %d
}
`, label, name, typ, value, ttl)
}

func TestDNSRecord(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	// A record that is not managed here must stay as it is.
	api.set("example.nl", fakeRecord{Type: "TXT", Name: "example.nl.", Value: "v=spf1 -all", TTL: 3600})
	const addr = "mijnhost_domain_dns_record.www"
	update := tfresource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
	}

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []tfresource.TestStep{
			{
				Config: recordConfig(url, "www", "www", "A", "192.0.2.1", 3600),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(addr, "name", "www"),
					checkRecords(api, "example.nl", "A", "www.example.nl.", 3600, "192.0.2.1"),
				),
			},
			{
				// A new value replaces the old one in place.
				Config:           recordConfig(url, "www", "www", "A", "192.0.2.2", 3600),
				ConfigPlanChecks: update,
				Check:            checkRecords(api, "example.nl", "A", "www.example.nl.", 3600, "192.0.2.2"),
			},
			{
				Config:           recordConfig(url, "www", "www", "A", "192.0.2.2", 300),
				ConfigPlanChecks: update,
				Check:            checkRecords(api, "example.nl", "A", "www.example.nl.", 300, "192.0.2.2"),
			},
			{
				// The same name written another way changes nothing.
				Config: recordConfig(url, "www", "WWW.example.nl.", "A", "192.0.2.2", 300),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName:                         addr,
				ImportState:                          true,
				ImportStateId:                        "example.nl/www/A/192.0.2.2",
				ImportStateVerify:                    true,
				ImportStateVerifyIgnore:              []string{"name"},
				ImportStateVerifyIdentifierAttribute: "value",
			},
			{
				// Another name is another record.
				Config: recordConfig(url, "www", "web", "A", "192.0.2.2", 300),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					checkRecords(api, "example.nl", "A", "web.example.nl.", 300, "192.0.2.2"),
					checkRecords(api, "example.nl", "A", "www.example.nl.", 0),
				),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if err := checkRecords(api, "example.nl", "A", "web.example.nl.", 0)(nil); err != nil {
				return err
			}
			return checkRecords(api, "example.nl", "TXT", "example.nl.", 3600, "v=spf1 -all")(nil)
		},
	})
}

// Two values of one name are two resources.
func TestDNSRecordTwoValues(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	config := providerBlock(url) + `
resource "mijnhost_domain_dns_record" "mx" {
  domain = "example.nl"
  name   = "@"
  type   = "MX"
  value  = "10 mail.example.nl."
}

resource "mijnhost_domain_dns_record" "backup" {
  domain = "example.nl"
  name   = "@"
  type   = "MX"
  value  = "20 backup.example.nl."
}
`
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []tfresource.TestStep{
			{
				Config: config,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					// ttl is not set: it takes the value of the API.
					tfresource.TestCheckResourceAttr("mijnhost_domain_dns_record.mx", "ttl", "3600"),
					checkRecords(api, "example.nl", "MX", "example.nl.", 3600, "10 mail.example.nl.", "20 backup.example.nl."),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		},
	})
}

// A CNAME has one value, so a change must replace it in place.
func TestDNSRecordCNAME(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []tfresource.TestStep{
			{
				Config: recordConfig(url, "blog", "blog.example.nl", "CNAME", "one.example.com.", 3600),
				Check:  checkRecords(api, "example.nl", "CNAME", "blog.example.nl.", 3600, "one.example.com."),
			},
			{
				Config: recordConfig(url, "blog", "blog.example.nl", "CNAME", "two.example.com.", 3600),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					checkRecords(api, "example.nl", "CNAME", "blog.example.nl.", 3600, "two.example.com."),
					func(*terraform.State) error {
						for _, call := range api.calls {
							if strings.HasPrefix(call, "DELETE") {
								return fmt.Errorf("the record was deleted: %v", api.calls)
							}
						}
						return nil
					},
				),
			},
		},
	})
}

func TestDNSRecordChecksValue(t *testing.T) {
	_, url := newFakeAPI(t, "example.nl")
	step := func(typ, value, want string) tfresource.TestStep {
		return tfresource.TestStep{
			Config:      recordConfig(url, "x", "x", typ, value, 3600),
			ExpectError: regexp.MustCompile(want),
		}
	}
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []tfresource.TestStep{
			step("CNAME", "host.example.com", `(?s)dot at the end.*host\.example\.com\.`),
			step("MX", "10 mail.example.com", `dot at the end`),
			step("SRV", "10 5 443 host.example.nl", `dot at the end`),
		},
	})
}

func TestDNSRecordExistsAlready(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	api.set("example.nl", fakeRecord{Type: "MX", Name: "example.nl.", Value: "10 mail.example.nl.", TTL: 3600})
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []tfresource.TestStep{{
			Config:      recordConfig(url, "mx", "@", "MX", "10 mail.example.nl.", 300),
			ExpectError: regexp.MustCompile(`(?s)there already.*example.nl/@/MX/10 mail.example.nl.`),
		}},
	})
	// The record that was there is left alone.
	if err := checkRecords(api, "example.nl", "MX", "example.nl.", 3600, "10 mail.example.nl.")(nil); err != nil {
		t.Fatal(err)
	}
}

func TestDNSRecordDeletedOutside(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	config := recordConfig(url, "txt", "_test", "TXT", "hello", 3600)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					api.mu.Lock()
					api.domains["example.nl"] = nil
					api.mu.Unlock()
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// An answer that is not JSON gives an error, not a crash.
func TestUnreadableAnswer(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	api.html = true
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []tfresource.TestStep{
			{
				Config:      recordConfig(url, "a", "www", "A", "192.0.2.1", 3600),
				ExpectError: regexp.MustCompile(`could not be read`),
			},
			{
				Config:      providerBlock(url) + `data "mijnhost_domain" "d" { domain = "example.nl" }`,
				ExpectError: regexp.MustCompile(`could not be read`),
			},
		},
	})
}

func TestDomain(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	config := func(nameservers, rest string) string {
		return providerBlock(url) + `
resource "mijnhost_domain" "d" {
  domain      = "example.nl"
  nameservers = ` + nameservers + `
` + rest + `
}
`
	}
	dnssec := `
  is_locked = false
  dnssec = {
    enabled = true
    pub_key = "mdsswUyr3DPW132mOi8V9xESWE8jTo0dxCjjnopKl+GqJxpVXckHAeF+KkxLbxILfDLUT0rAK9iUzy1L53eKGQ=="
    flags   = 257
    alg     = 13
  }`
	const addr = "mijnhost_domain.d"

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []tfresource.TestStep{
			{
				// The registry keeps the names in lower case, without the dot.
				Config: config(`["NS1.example.net.", "ns2.example.net"]`, dnssec),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(addr, "nameservers.0", "NS1.example.net."),
					tfresource.TestCheckResourceAttr(addr, "is_locked", "false"),
					tfresource.TestCheckResourceAttr(addr, "status", "Active"),
					tfresource.TestCheckResourceAttr(addr, "dnssec_enabled", "1"),
					// The API sends the algorithm as a number; the
					// description has it as text.
					tfresource.TestCheckResourceAttr(addr, "dnssec_keys.0.alg", "13"),
					func(*terraform.State) error {
						api.mu.Lock()
						defer api.mu.Unlock()
						if got := strings.Join(api.settings["example.nl"].Nameservers, " "); got != "ns1.example.net ns2.example.net" {
							return fmt.Errorf("nameservers: %s", got)
						}
						// protocol has one value and is sent without being set.
						sec, _ := api.puts[len(api.puts)-1]["dnssec"].(map[string]any)
						if fmt.Sprint(sec["protocol"]) != "3" || fmt.Sprint(sec["alg"]) != "13" {
							return fmt.Errorf("dnssec sent: %v", sec)
						}
						return nil
					},
				),
			},
			{
				// The registry returns the names in another order.
				PreConfig: func() {
					api.mu.Lock()
					api.settings["example.nl"].Nameservers = []string{"ns2.example.net", "ns1.example.net"}
					api.mu.Unlock()
				},
				Config: config(`["NS1.example.net.", "ns2.example.net"]`, dnssec),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// Someone locks the domain outside OpenTofu.
				PreConfig: func() {
					api.mu.Lock()
					api.settings["example.nl"].Locked = true
					api.mu.Unlock()
				},
				Config: config(`["NS1.example.net.", "ns2.example.net"]`, dnssec),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error {
					api.mu.Lock()
					defer api.mu.Unlock()
					if api.settings["example.nl"].Locked {
						return fmt.Errorf("the domain is still locked")
					}
					return nil
				},
			},
			{
				Config: config(`["ns1.example.net", "ns3.example.net"]`, dnssec),
				Check:  tfresource.TestCheckResourceAttr(addr, "nameservers.1", "ns3.example.net"),
			},
			{
				ResourceName:                         addr,
				ImportState:                          true,
				ImportStateId:                        "example.nl",
				ImportStateVerify:                    true,
				ImportStateVerifyIgnore:              []string{"dnssec"},
				ImportStateVerifyIdentifierAttribute: "domain",
			},
		},
		// Destroying only stops managing the domain: it is never cancelled.
		CheckDestroy: func(*terraform.State) error {
			api.mu.Lock()
			defer api.mu.Unlock()
			for _, call := range api.calls {
				if strings.HasPrefix(call, "DELETE") {
					return fmt.Errorf("the domain was deleted: %s", call)
				}
			}
			return nil
		},
	})
}

func TestDomainDataSource(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	api.settings["example.nl"].DNSSEC = true
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []tfresource.TestStep{
			{
				Config: providerBlock(url) + `data "mijnhost_domain" "d" { domain = "example.nl" }`,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr("data.mijnhost_domain.d", "status", "Active"),
					tfresource.TestCheckResourceAttr("data.mijnhost_domain.d", "nameservers.#", "2"),
					tfresource.TestCheckResourceAttr("data.mijnhost_domain.d", "dnssec_enabled", "1"),
				),
			},
			{
				Config:      providerBlock(url) + `data "mijnhost_domain" "d" { domain = "not-mine.nl" }`,
				ExpectError: regexp.MustCompile(`400`),
			},
		},
	})
}

func checkRecords(api *fakeAPI, domain, typ, name string, ttl int, values ...string) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		got := map[string]bool{}
		for _, r := range api.records(domain) {
			if r.Type != typ || r.Name != name {
				continue
			}
			got[r.Value] = true
			if r.TTL != ttl {
				return fmt.Errorf("%s %s %q: TTL %d, want %d", typ, name, r.Value, r.TTL, ttl)
			}
		}
		if len(got) != len(values) {
			return fmt.Errorf("%s %s: have %v, want %v", typ, name, got, values)
		}
		for _, v := range values {
			if !got[v] {
				return fmt.Errorf("%s %s: %q missing, have %v", typ, name, v, got)
			}
		}
		return nil
	}
}
