# OpenTofu and Terraform provider for mijn.host

Manage what you have at [mijn.host](https://mijn.host) ([my.host](https://my.host)) with OpenTofu or Terraform: domains, DNS records, hosting packages, VPS and more.

```hcl
terraform {
  required_providers {
    mijnhost = {
      source = "desyncdotdev/mijnhost"
    }
  }
}

provider "mijnhost" {}

resource "mijnhost_domain_dns_record" "www" {
  domain = "example.nl"
  name   = "www"
  type   = "A"
  value  = "192.0.2.10"
}
```

Create a token in the control panel under **My account → API access** and set it as `MIJNHOST_TOKEN`. The provider only needs the scopes for what you manage, such as `domains` with `write` for DNS records.

## OpenTofu and Terraform

The configuration above is the same for both. OpenTofu installs the provider from the [OpenTofu registry](https://search.opentofu.org/provider/desyncdotdev/mijnhost) and Terraform from the [Terraform registry](https://registry.terraform.io/providers/desyncdotdev/mijnhost).

| | OpenTofu | Terraform |
|---|---|---|
| Install the provider | `tofu init` | `terraform init` |
| Show and make the changes | `tofu plan`, `tofu apply` | `terraform plan`, `terraform apply` |
| Import on the command line | `tofu import <address> <id>` | `terraform import <address> <id>` |

An `import` block works the same in both (Terraform 1.5 or later). The page of each resource in [`docs/`](docs/) gives its id:

```hcl
import {
  to = mijnhost_domain_dns_record.www
  id = "example.nl/www/A/192.0.2.10"
}
```

## What it can do

The whole provider is built from the API description of mijn.host. No resource or data source has code of its own, so the provider follows the API by itself.

| Kind | How many | What they are |
|---|---|---|
| Data sources | One per `GET` operation | Everything the API can read, such as `mijnhost_domain`, `mijnhost_domain_contacts` and `mijnhost_hosting_mailboxes`. |
| Resources | One per group of operations that manages one thing | Such as `mijnhost_domain`, `mijnhost_domain_dns_record`, `mijnhost_domain_dns_template`, `mijnhost_vps_ssh_key` and `mijnhost_hosting_php`. |

[`docs/`](docs/) has every resource and data source with its settings. [`spec/coverage.md`](spec/coverage.md) lists what each operation of the API is in the provider.

Names come from the path: `GET /domains/contacts/{id}` is the data source `mijnhost_domain_contact`, and `GET /hosting/{id}/mailboxes` is `mijnhost_hosting_mailboxes`.

### What is not in the provider

- **Ordering.** Buying a domain, hosting package, VPS or Supabase project is done in the control panel. The provider manages them once they exist, and destroying a resource never cancels one.
- **Commands.** Restart, restore a backup and the like are not a state to manage.
- **Resources the API description is too thin for.** A resource is only built when the description says which item a create made and what a read returns. [`spec/coverage.md`](spec/coverage.md) gives the reason for each one that is left out, and [`spec/feedback.md`](spec/feedback.md) lists the gaps in the description to pass on to mijn.host. When the description says more, the resource appears by itself.

### How far to trust it

The DNS record and domain resources are tested against a fake API that behaves like the real one. The other resources and the data sources are tested against the API description only: nobody has tried each of them against a real account.

- Where the description leaves out what a value holds, the attribute is JSON text; read it with `jsondecode`.
- Where the API sends another type than the description says, such as a number as text, the provider reads it anyway. A value it cannot read is left empty, with a warning.
- An attribute you set stays as you wrote it. A change shows up when the API has another value for something you set; what the API fills in by itself is no change.

### DNS records

`mijnhost_domain_dns_record` is one value of a record, as the API has it. Other records of the domain are left alone.

- `name` is `@` for the domain itself, a label such as `www`, or the full name.
- A hostname in the value of a `CNAME`, `ALIAS`, `NS`, `MX` or `SRV` record ends in a dot.
- A new `value` or `ttl` changes the record in place. A new `name` or `type` is another record.

A name with several values is one resource per value:

```hcl
locals {
  mx = ["10 mail.example.nl.", "20 backup.example.nl."]
}

resource "mijnhost_domain_dns_record" "mx" {
  for_each = toset(local.mx)

  domain = "example.nl"
  name   = "@"
  type   = "MX"
  value  = each.value
}
```

### Domains

`mijnhost_domain` manages the registrar settings of a domain in your account: nameservers, transfer lock, DNSSEC, forwarder and tags. Destroying it only stops managing the domain.

The order and the spelling of `nameservers` make no difference. `dnssec` is sent to the registry as you set it; the provider does not see a change to the key that is made outside OpenTofu or Terraform.

## How it stays up to date

mijn.host changes its API often. Once a day, the [spec-sync](.github/workflows/spec-sync.yml) workflow downloads the API description and rebuilds the resources, the data sources and the docs from it. When the provider's catalog changes, the API change is breaking, or it is run by hand, it opens a pull request that lists the changes. A change that only touches descriptions or the saved spec stays in the diff against main and comes along with the next pull request. Merging a pull request that changes the provider or its descriptions leads to a release through release-please.

The API description comes from two places, because neither is complete on its own:

- `https://mijn.host/api/v2/openapi.json`, which mijn.host publishes. This is the main source.
- The export of the [documentation site](https://mijn.host/api/doc), for the endpoints the first one is missing.

[`tools/specsync`](tools/specsync) merges them, fills in missing operation names and removes what code generators read wrongly. The result is [`spec/mijnhost.json`](spec/mijnhost.json); [`spec/operations.md`](spec/operations.md) lists every operation, so a pull request shows at a glance what changed.

[`tools/providergen`](tools/providergen) then turns the operations into resources and data sources. It writes them to [`internal/provider/catalog.gen.json`](internal/provider/catalog.gen.json), and [`internal/provider`](internal/provider) serves them all with one implementation for resources and one for data sources.

What the description cannot say is in [`tools/providergen/config.json`](tools/providergen/config.json), as data:

- **Rules** for how an attribute may be written, such as "this is the name of a DNS record" or "the order of this list makes no difference". [`internal/provider/rules.go`](internal/provider/rules.go) has the list of rules.
- **Paths to skip**, with the reason.

## Development

You need [mise](https://mise.jdx.dev). It installs Go, OpenTofu and the other tools at the versions in [`mise.toml`](mise.toml).

| Command | What it does |
|---|---|
| `mise run test` | Runs the tests. They run real OpenTofu plans against a fake mijn.host API, so they need no account. |
| `mise run lint` | Lints and checks formatting. |
| `mise run generate` | Rebuilds the spec from the saved copies, the resources and data sources, and the docs. Sends no request to mijn.host. |
| `mise run spec` | Downloads the spec from mijn.host and rebuilds `spec/mijnhost.json`. |

Use [Conventional Commits](https://www.conventionalcommits.org) for commit messages and pull request titles; release-please builds the changelog and the version from them. Commits with `ci` or `chore` do not lead to a release.

## License

[MIT](LICENSE)
