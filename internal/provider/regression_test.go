package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

// A create that fails half way takes back what it added, so the next apply
// can start again.
func TestDNSRecordSetCreateFailsHalfWay(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	api.failPost = 2
	config := providerBlock(url) + `
resource "mijnhost_dns_record_set" "a" {
  domain = "example.nl"
  name   = "www"
  type   = "A"
  values = ["192.0.2.1", "192.0.2.2"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config, ExpectError: regexp.MustCompile(`Could not add DNS record`)},
			{
				PreConfig: func() {
					if err := checkRecords(api, "example.nl", "A", "www.example.nl.", 0)(nil); err != nil {
						t.Fatalf("records were left behind: %v", err)
					}
				},
				Config: config,
				Check:  checkRecords(api, "example.nl", "A", "www.example.nl.", 3600, "192.0.2.1", "192.0.2.2"),
			},
		},
	})
}

// An answer that is not JSON gives an error, not a crash.
func TestDNSRecordSetUnreadableAnswer(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	api.html = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(url) + `
resource "mijnhost_dns_record_set" "a" {
  domain = "example.nl"
  name   = "www"
  type   = "A"
  values = ["192.0.2.1"]
}
`,
				ExpectError: regexp.MustCompile(`could not be read`),
			},
			{
				Config:      providerBlock(url) + `data "mijnhost_domain" "d" { domain = "example.nl" }`,
				ExpectError: regexp.MustCompile(`could not be read`),
			},
		},
	})
}

// Writing the same name or domain another way updates in place.
func TestDNSRecordSetSameNameOtherSpelling(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	config := func(domain, name string) string {
		return providerBlock(url) + `
resource "mijnhost_dns_record_set" "mx" {
  domain = "` + domain + `"
  name   = "` + name + `"
  type   = "MX"
  values = ["10 mail.example.nl."]
}
`
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config("example.nl", "@")},
			{
				Config: config("Example.NL", "example.nl."),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("mijnhost_dns_record_set.mx", plancheck.ResourceActionUpdate)},
				},
				Check: checkRecords(api, "example.nl", "MX", "example.nl.", 3600, "10 mail.example.nl."),
			},
			{
				ResourceName:            "mijnhost_dns_record_set.mx",
				ImportState:             true,
				ImportStateId:           "example.nl/MX/@",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"domain", "name", "id"},
			},
		},
	})
}

func TestDNSRecordSetChecksValues(t *testing.T) {
	_, url := newFakeAPI(t, "example.nl")
	step := func(typ, values, want string) resource.TestStep {
		return resource.TestStep{
			Config: providerBlock(url) + `
resource "mijnhost_dns_record_set" "x" {
  domain = "example.nl"
  name   = "x"
  type   = "` + typ + `"
  ttl    = 0
  values = ` + values + `
}
`,
			ExpectError: regexp.MustCompile(want),
		}
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			step("A", `["192.0.2.1"]`, `(?s)ttl.*at least 1`),
			step("CNAME", `["host.example.com"]`, `(?s)trailing dot.*host\.example\.com\.`),
			step("MX", `["10 mail.example.com"]`, `trailing dot`),
			step("SRV", `["10 5 443 host.example.nl"]`, `trailing dot`),
		},
	})
}
