# Agent notes

OpenTofu provider for mijn.host (Terraform works too), built on the Terraform Plugin Framework.
Validate every change with `mise run test` and `mise run lint`. Use Conventional Commits. Never
edit `CHANGELOG.md` or `.release-please-manifest.json`; release-please owns them.

OpenTofu comes first: write examples and docs with `tofu`, and do not use features that only
Terraform has, such as actions.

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
  `spec/feedback.md`, `internal/apiclient/client.gen.go`, `internal/provider/catalog.gen.json` and
  `docs/`. Run `mise run generate` instead; CI fails when they are not current.
- `spec/upstream/` holds the downloaded copies. Only `mise run spec` and the spec-sync workflow
  change them.
- Hand-written: `tools/specsync`, `tools/providergen`, `internal/catalog`, `internal/mijnhost`
  (token, retries, errors, DNS helpers) and `internal/provider` (resources, data sources and the
  one implementation behind every generated data source).

## Generated data sources

Every GET operation of the API is a data source, with no code of its own:

- `tools/providergen` reads `spec/mijnhost.json` and writes `internal/provider/catalog.gen.json`:
  per data source its name, path, inputs and attributes.
- `internal/provider/generated_data_source.go` serves every entry of that catalog. It reads
  loosely, because the API description is not always right: a number sent as text or an empty list
  where an object belongs is read; what cannot be read becomes null with a warning.
- `tools/providergen/config.json` holds what the spec cannot tell: which data sources and
  resources are hand-written and the operations they call, and the fields that are known to have
  another type than the spec says.

To change how a generated data source looks, change the generator or the implementation, never
the catalog. A hand-written data source wins over a generated one with the same name: list it in
`config.json`. The name of a data source is part of what users write, so a change to the naming
rules in `tools/providergen` is a breaking change.

`spec/coverage.md` lists what every operation is in the provider. `spec/feedback.md` lists where
the API description is incomplete or wrong, to pass on to my.host.

## Requests to mijn.host

Never send many requests to mijn.host: no crawling of the documentation site, no loops over
endpoints. `mise run spec` sends two requests; everything else works from the saved copies. The
tests use a fake API in `internal/provider/fake_server_test.go`. Keep it in step with the
descriptions in `spec/mijnhost.json` when a resource starts using an endpoint.

## Adding a resource

1. Find the operations in `spec/operations.md` and their fields in `spec/mijnhost.json`.
2. Add helpers to `internal/mijnhost` that call `c.API` and check the answer with `Check`.
3. Add the resource to `internal/provider`, register it in `provider.go`, and add an example under
   `examples/`.
4. List the resource and its operations under `handwritten` in `tools/providergen/config.json`.
5. Teach the fake API the endpoints and add tests.
6. Run `mise run generate`, `mise run test` and `mise run lint`.
