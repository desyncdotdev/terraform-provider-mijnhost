package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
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

func TestDNSRecordSet(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	// A record set that is not managed here must stay as it is.
	api.set("example.nl", fakeRecord{Type: "TXT", Name: "example.nl.", Value: "v=spf1 -all", TTL: 3600})

	config := func(values string, ttl int) string {
		return providerBlock(url) + fmt.Sprintf(`
resource "mijnhost_dns_record_set" "www" {
  domain = "example.nl"
  name   = "www"
  type   = "A"
  ttl    = %d
  values = %s
}
`, ttl, values)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: config(`["192.0.2.1", "192.0.2.2"]`, 3600),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("mijnhost_dns_record_set.www", "id", "example.nl/A/www"),
					resource.TestCheckResourceAttr("mijnhost_dns_record_set.www", "fqdn", "www.example.nl."),
					resource.TestCheckResourceAttr("mijnhost_dns_record_set.www", "values.#", "2"),
					checkRecords(api, "example.nl", "A", "www.example.nl.", 3600, "192.0.2.1", "192.0.2.2"),
				),
			},
			{
				// One value replaced, one added, and a new TTL.
				Config: config(`["192.0.2.1", "192.0.2.3", "192.0.2.4"]`, 600),
				Check:  checkRecords(api, "example.nl", "A", "www.example.nl.", 600, "192.0.2.1", "192.0.2.3", "192.0.2.4"),
			},
			{
				// Only the TTL changes.
				Config: config(`["192.0.2.1", "192.0.2.3", "192.0.2.4"]`, 300),
				Check:  checkRecords(api, "example.nl", "A", "www.example.nl.", 300, "192.0.2.1", "192.0.2.3", "192.0.2.4"),
			},
			{
				ResourceName:      "mijnhost_dns_record_set.www",
				ImportState:       true,
				ImportStateId:     "example.nl/A/www",
				ImportStateVerify: true,
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if err := checkRecords(api, "example.nl", "A", "www.example.nl.", 0)(nil); err != nil {
				return err
			}
			return checkRecords(api, "example.nl", "TXT", "example.nl.", 3600, "v=spf1 -all")(nil)
		},
	})
}

func TestDNSRecordSetCNAME(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	config := func(target string) string {
		return providerBlock(url) + fmt.Sprintf(`
resource "mijnhost_dns_record_set" "blog" {
  domain = "example.nl"
  name   = "blog.example.nl"
  type   = "CNAME"
  values = [%q]
}
`, target)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config("one.example.com."), Check: checkRecords(api, "example.nl", "CNAME", "blog.example.nl.", 3600, "one.example.com.")},
			// A CNAME has one value, so a change must replace it in place.
			{Config: config("two.example.com."), Check: checkRecords(api, "example.nl", "CNAME", "blog.example.nl.", 3600, "two.example.com.")},
		},
	})
}

func TestDNSRecordSetValidation(t *testing.T) {
	_, url := newFakeAPI(t, "example.nl")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(url) + `
resource "mijnhost_dns_record_set" "x" {
  domain = "example.nl"
  name   = "x"
  type   = "CNAME"
  values = ["a.example.com.", "b.example.com."]
}
`,
				ExpectError: regexp.MustCompile(`only one value`),
			},
			{
				Config: providerBlock(url) + `
resource "mijnhost_dns_record_set" "x" {
  domain = "example.nl"
  name   = "x"
  type   = "SPF"
  values = ["v=spf1 -all"]
}
`,
				ExpectError: regexp.MustCompile(`value must be one of`),
			},
		},
	})
}

func TestDNSRecordSetExistsAlready(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	api.set("example.nl", fakeRecord{Type: "MX", Name: "example.nl.", Value: "10 mail.example.nl.", TTL: 3600})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{{
			Config: providerBlock(url) + `
resource "mijnhost_dns_record_set" "mx" {
  domain = "example.nl"
  name   = "@"
  type   = "MX"
  values = ["20 other.example.nl."]
}
`,
			ExpectError: regexp.MustCompile(`(?s)already exists.*example.nl/MX/@`),
		}},
	})
	// The records that were there are left alone.
	if err := checkRecords(api, "example.nl", "MX", "example.nl.", 3600, "10 mail.example.nl.")(nil); err != nil {
		t.Fatal(err)
	}
}

func TestDNSRecordSetDeletedOutside(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	config := providerBlock(url) + `
resource "mijnhost_dns_record_set" "txt" {
  domain = "example.nl"
  name   = "_test"
  type   = "TXT"
  values = ["hello"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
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

func TestDomainDataSource(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	api.settings["example.nl"].DNSSEC = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(url) + `data "mijnhost_domain" "d" { domain = "example.nl" }`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.mijnhost_domain.d", "status", "Active"),
					resource.TestCheckResourceAttr("data.mijnhost_domain.d", "nameservers.#", "2"),
					resource.TestCheckResourceAttr("data.mijnhost_domain.d", "dnssec_enabled", "true"),
				),
			},
			{
				Config:      providerBlock(url) + `data "mijnhost_domain" "d" { domain = "not-mine.nl" }`,
				ExpectError: regexp.MustCompile(`400`),
			},
		},
	})
}

func checkRecords(api *fakeAPI, domain, typ, name string, ttl int, values ...string) resource.TestCheckFunc {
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
