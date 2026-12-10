# OpenTofu provider for mijn.host

Manage your [mijn.host](https://mijn.host) ([my.host](https://my.host)) domains, their nameservers and DNSSEC, and DNS records with OpenTofu. It works with Terraform too.

```hcl
terraform {
  required_providers {
    mijnhost = {
      source = "desyncdotdev/mijnhost"
    }
  }
}

provider "mijnhost" {}

resource "mijnhost_dns_record_set" "www" {
  domain = "example.nl"
  name   = "www"
  type   = "A"
  values = ["192.0.2.10"]
}
```

Create a token in the control panel under **My account → API access** and set it as `MIJNHOST_TOKEN`. The provider only needs the scopes for what you manage, such as `domains` with `write` for DNS records.

## What it can do

| Name | Kind | What it is for |
|---|---|---|
| `mijnhost_dns_record_set` | resource | All records of a domain with one name and type, such as the MX records. Other records of the domain are left alone. |
| `mijnhost_domain` | resource | The registrar settings of a domain in your account: nameservers, transfer lock and DNSSEC. Destroying it only stops managing the domain. |
| `mijnhost_domain` | data source | Details of a domain: status, renewal date, nameservers, DNSSEC. |
| every other read of the API | data source | One data source per `GET` operation, built from the API description: `mijnhost_domain_contacts`, `mijnhost_hosting_mailboxes`, `mijnhost_vps` and over a hundred more. |

See [`docs/`](docs/) for every setting, and [`spec/coverage.md`](spec/coverage.md) for what each operation of the API is in the provider.

### Data sources built from the API description

```hcl
data "mijnhost_domain_dns_template" "web" {
  id = 3
}

output "records" {
  value = data.mijnhost_domain_dns_template.web.records
}
```

These data sources follow the API by themselves: a new `GET` operation is a new data source in the next release, and a new field is a new attribute. Their names come from the path, so `GET /domains/contacts/{id}` is `mijnhost_domain_contact` and `GET /hosting/{id}/mailboxes` is `mijnhost_hosting_mailboxes`.

They are only as good as the API description, and nobody has tried each of them against a real account:

- Where the description leaves out what a value holds, the attribute is JSON text; read it with `jsondecode`.
- Where the API sends another type than the description says, such as a number as text, the provider reads it anyway. A value it cannot read is left empty, with a warning.

[`spec/feedback.md`](spec/feedback.md) lists these gaps in the description.

## How it stays up to date

mijn.host changes its API often. Once a day, the [spec-sync](.github/workflows/spec-sync.yml) workflow downloads the API description and rebuilds the API client, the data sources and the docs from it. When something changed, it opens a pull request that lists the changes. Merging that pull request leads to a release through release-please.

The API description comes from two places, because neither is complete on its own:

- `https://mijn.host/api/v2/openapi.json`, which mijn.host publishes. This is the main source.
- The export of the [documentation site](https://mijn.host/api/doc), for the endpoints the first one is missing.

[`tools/specsync`](tools/specsync) merges them, fills in missing operation names and removes what code generators read wrongly. The result is [`spec/mijnhost.json`](spec/mijnhost.json); [`spec/operations.md`](spec/operations.md) lists every operation, so a pull request shows at a glance what changed.

[`tools/providergen`](tools/providergen) then turns every `GET` operation into a data source. It writes them to [`internal/provider/catalog.gen.json`](internal/provider/catalog.gen.json), and one implementation in [`internal/provider`](internal/provider) serves them all.

Resources are written by hand, in [`internal/provider`](internal/provider).

## Development

You need [mise](https://mise.jdx.dev). It installs Go, OpenTofu and the other tools at the versions in [`mise.toml`](mise.toml).

| Command | What it does |
|---|---|
| `mise run test` | Runs the tests. They run real OpenTofu plans against a fake mijn.host API, so they need no account. |
| `mise run lint` | Lints and checks formatting. |
| `mise run generate` | Rebuilds the spec from the saved copies, the API client, the data sources and the docs. Sends no request to mijn.host. |
| `mise run spec` | Downloads the spec from mijn.host and rebuilds `spec/mijnhost.json`. |

Use [Conventional Commits](https://www.conventionalcommits.org) for commit messages and pull request titles; release-please builds the changelog and the version from them.

## License

[MIT](LICENSE)
