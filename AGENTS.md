# Agent notes

OpenTofu and Terraform provider for mijn.host, built on the Terraform Plugin Framework.
Validate every change with `mise run test` and `mise run lint`. Use Conventional Commits. Never
edit `CHANGELOG.md` or `.github/.release-please-manifest.json`; release-please owns them.

OpenTofu comes first: name it before Terraform and do not use features that only Terraform has,
such as actions. Where users run a command, such as `init` or `import`, docs show both `tofu` and
`terraform`; where one configuration works for both, show it once and say so. The tests run on
OpenTofu.

## Private information

This repository is public. Never write anything about a real mijn.host account in it: no domain
names anyone owns or manages, no IP addresses, DNS record values, nameservers, customer numbers,
names or email addresses. Use `example.nl`, `example.com` and addresses from `192.0.2.0/24`
instead. This goes for code, tests, examples, docs, commit messages, pull request titles and
descriptions, comments, issues and release notes.

Results of a test against a real account stay out of the repository and out of pull requests:
report them only to the person you work with. Before every commit, push, pull request, comment or
issue, check the text for real domains and account details.

## Generated and hand-written code

- Generated, never edit by hand: `spec/mijnhost.json`, `spec/operations.md`, `spec/coverage.md`,
  `spec/feedback.md`, `internal/provider/catalog.gen.json` and `docs/`. Run `mise run generate`
  instead; CI fails when they are not current.
- `spec/upstream/` holds the downloaded copies. Only `mise run spec` and the spec-sync workflow
  change them.
- Hand-written: `tools/specsync`, `tools/providergen`, `internal/catalog`, `internal/mijnhost`
  (token, retries, errors, one write at a time), `internal/provider`, and `examples/` and
  `templates/`, from which `docs/` is built.

## Everything is generated

No resource or data source has code of its own. Do not add one by hand.

- `tools/providergen` reads `spec/mijnhost.json` and writes `internal/provider/catalog.gen.json`:
  every data source and resource with its paths, parameters and attributes. `main.go` builds the
  data sources, one per GET operation; `resources.go` finds the operations that together manage
  one thing and says in its comments when they are a resource.
- `internal/provider/generated_data_source.go` and `generated_resource.go` serve every entry of
  that catalog. They read loosely, because the API description is not always right: a number sent
  as text or an empty list where an object belongs is read; what cannot be read becomes null with
  a warning.
- `tools/providergen/config.json` holds what the spec cannot tell: rules for attributes, paths
  that are no resource with the reason, and the fields that are known to have another type than
  the spec says.

To change how something generated looks or behaves, change the generator or the implementation,
never the catalog. The names of resources, data sources and attributes are what users write, so
a change to the naming rules in `tools/providergen` is a breaking change.

`spec/coverage.md` lists what every operation is in the provider, with the reason for each
resource that is left out. `spec/feedback.md` lists where the API description is incomplete or
wrong, to pass on to my.host.

## When a resource needs something the spec does not say

Add a rule, not code for one resource:

1. Look in `internal/provider/rules.go` for a rule that fits, such as `dns_name` or `set`.
2. Give it to the attribute under `rules` in `tools/providergen/config.json`.
3. Only when no rule fits, add one to `rules.go`: small, named after what it means, and usable by
   any resource. Describe it in the list at the top of that file and add it to `TestEquivalent`
   or a test of its own.
4. Run `mise run generate`, `mise run test` and `mise run lint`.

A resource that the generator leaves out because the spec is too thin stays out until the spec
says more. Do not guess what the API does.

## Requests to mijn.host

Never send many requests to mijn.host: no crawling of the documentation site, no loops over
endpoints. `mise run spec` sends two requests; everything else works from the saved copies. The
tests use fake APIs in `internal/provider/fake_server_test.go` and `generated_resource_test.go`.
Keep them in step with the descriptions in `spec/mijnhost.json`.
