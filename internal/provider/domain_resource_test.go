package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const testDNSKey = "mdsswUyr3DPW132mOi8V9xESWE8jTo0dxCjjnopKl+GqJxpVXckHAeF+KkxLbxILfDLUT0rAK9iUzy1L53eKGQ=="

func TestDomainResource(t *testing.T) {
	api, url := newFakeAPI(t, "example.nl")
	config := func(body string) string {
		return providerBlock(url) + fmt.Sprintf(`
resource "mijnhost_domain" "d" {
  domain = "example.nl"
%s
}
`, body)
	}
	puts := func(n int) resource.TestCheckFunc {
		return func(*terraform.State) error {
			api.mu.Lock()
			defer api.mu.Unlock()
			if len(api.puts) != n {
				return fmt.Errorf("%d PUT requests, want %d: %v", len(api.puts), n, api.puts)
			}
			return nil
		}
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				// Adopting the domain changes nothing at mijn.host.
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					puts(0),
					resource.TestCheckResourceAttr("mijnhost_domain.d", "id", "example.nl"),
					resource.TestCheckResourceAttr("mijnhost_domain.d", "nameservers.#", "2"),
					resource.TestCheckResourceAttr("mijnhost_domain.d", "is_locked", "true"),
					resource.TestCheckResourceAttr("mijnhost_domain.d", "status", "Active"),
				),
			},
			{
				// The registry stores them in lower case without the dot; the
				// plan after apply must still be empty.
				Config: config(`  nameservers = ["Ada.NS.cloudflare.com.", "bob.ns.cloudflare.com"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					puts(1),
					func(*terraform.State) error {
						ns := api.settings["example.nl"].Nameservers
						if len(ns) != 2 || ns[0] != "ada.ns.cloudflare.com" {
							return fmt.Errorf("nameservers at mijn.host: %v", ns)
						}
						return nil
					},
				),
			},
			{
				// Changed in the control panel: the next plan puts them back.
				PreConfig: func() {
					api.mu.Lock()
					api.settings["example.nl"].Nameservers = []string{"ns1.mijn.host", "ns2.mijn.host"}
					api.mu.Unlock()
				},
				Config: config(`  nameservers = ["Ada.NS.cloudflare.com.", "bob.ns.cloudflare.com"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("mijnhost_domain.d", plancheck.ResourceActionUpdate)},
				},
				Check: puts(2),
			},
			{
				Config: config(`
  nameservers = ["ada.ns.cloudflare.com", "bob.ns.cloudflare.com"]
  dnssec = {
    enabled    = true
    public_key = "` + testDNSKey + `"
    flags      = 257
    algorithm  = "13"
  }
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					puts(3),
					resource.TestCheckResourceAttr("mijnhost_domain.d", "dnssec.algorithm", "13"),
					func(*terraform.State) error {
						d := api.settings["example.nl"]
						if !d.DNSSEC || len(d.Keys) != 1 || fmt.Sprint(d.Keys[0]["alg"]) != "13" || fmt.Sprint(d.Keys[0]["flags"]) != "257" {
							return fmt.Errorf("DNSSEC at mijn.host: %v %v", d.DNSSEC, d.Keys)
						}
						return nil
					},
				),
			},
			{
				Config: config(`
  nameservers = ["ada.ns.cloudflare.com", "bob.ns.cloudflare.com"]
  dnssec = {
    enabled = false
  }
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					puts(4),
					func(*terraform.State) error {
						if api.settings["example.nl"].DNSSEC {
							return fmt.Errorf("DNSSEC still on")
						}
						return nil
					},
				),
			},
			{
				Config: config(`  nameserver_profile = "default-mijnhost"`),
				Check: func(*terraform.State) error {
					if ns := api.settings["example.nl"].Nameservers; ns[0] != "ns1.mijn.host" {
						return fmt.Errorf("nameservers at mijn.host: %v", ns)
					}
					return nil
				},
			},
			{
				ResourceName:            "mijnhost_domain.d",
				ImportState:             true,
				ImportStateId:           "Example.nl.",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"nameserver_profile", "dnssec"},
			},
		},
		CheckDestroy: func(*terraform.State) error {
			// Destroy only stops managing the domain.
			api.mu.Lock()
			defer api.mu.Unlock()
			if _, ok := api.settings["example.nl"]; !ok {
				return fmt.Errorf("domain gone")
			}
			for _, c := range api.calls {
				if c == "DELETE /domains/example.nl" {
					return fmt.Errorf("destroy cancelled the domain")
				}
			}
			return nil
		},
	})
}

func TestDomainResourceValidation(t *testing.T) {
	_, url := newFakeAPI(t, "example.nl")
	step := func(body, want string) resource.TestStep {
		return resource.TestStep{
			Config:      providerBlock(url) + `resource "mijnhost_domain" "d" {` + "\n  domain = \"example.nl\"\n" + body + "\n}",
			ExpectError: regexp.MustCompile(want),
		}
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			step(`  nameservers = ["a.ns.example.com"]
  nameserver_profile = "default-mijnhost"`, `(?s)Invalid Attribute Combination`),
			step(`  dnssec = { enabled = true }`, `(?s)set public_key too`),
			step(`  dnssec = {
    enabled = false
    flags   = 257
  }`, `leave out public_key`),
			step(`  dnssec = {
    enabled    = true
    public_key = "x"
    flags      = 1
    algorithm  = 13
  }`, `value must be one of`),
		},
	})
}

func TestDomainResourceNotInAccount(t *testing.T) {
	_, url := newFakeAPI(t, "example.nl")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{{
			Config:      providerBlock(url) + `resource "mijnhost_domain" "d" { domain = "not-mine.nl" }`,
			ExpectError: regexp.MustCompile(`(?s)must already\s+be in your account`),
		}},
	})
}
