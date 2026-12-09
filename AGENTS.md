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

- Generated, never edit by hand: `spec/mijnhost.json`, `spec/operations.md`,
  `internal/apiclient/client.gen.go` and `docs/`. Run `mise run generate` instead; CI fails when
  they are not current.
- `spec/upstream/` holds the downloaded copies. Only `mise run spec` and the spec-sync workflow
  change them.
- Hand-written: `tools/specsync`, `internal/mijnhost` (token, retries, errors, DNS helpers) and
  `internal/provider` (resources and data sources).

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
4. Teach the fake API the endpoints and add tests.
5. Run `mise run generate`, `mise run test` and `mise run lint`.
