# terraform-provider-fivenines

Terraform provider for the FiveNines monitoring API.

Cross-cutting engineering debt and deferred work lives in `TODOS.md`; API-parity
work is tracked in GitHub issues #5-#26.

## Build and test

- `make build` / `make test` / `make fmt` — standard targets.
- `make testacc` runs the acceptance suite (`internal/provider/*_resource_test.go`)
  against a live organisation, creating and destroying real resources. It needs
  `TF_ACC=1`, the acceptance organisation's `FIVENINES_API_KEY` and the
  `terraform` CLI on `PATH`; without `TF_ACC` those tests skip, so `make test`
  stays offline. See "Acceptance suite" below for where it runs.
- `internal/provider/*_plan_test.go` is a third tier and is *not* gated on the
  acceptance org, despite living in the same package. `planTest` in
  `plan_test_harness_test.go` points real Terraform at an `httptest` server and
  sets `TF_ACC` itself, so those cases run under plain `make test` wherever the
  `terraform` binary is, and skip only when it is missing. They are the only
  tests that exercise plan validation: the unit tests drive Create and Update
  directly, which skips the step where Terraform compares the plan to the
  configuration. Add one when a resource's or a data source's plan-time behaviour
  is non-trivial: a data source's `ValidateConfig` refusal is reachable only from
  a real plan, so a unit test that calls `Read` directly never sees it.
- `make docs` runs `tfplugindocs generate --provider-name fivenines
  --rendered-provider-name terraform-provider-fivenines`. The flags are not
  optional: tfplugindocs derives the provider name from the directory name, so
  from a checkout not named `terraform-provider-fivenines` (a git worktree, for
  example) a bare `tfplugindocs generate` deletes `docs/` and then fails
  mid-render. The flagged form is byte-identical to the bare command CI runs from
  the correctly-named checkout, so use `make docs` rather than calling the tool
  directly.
- CI regenerates docs and fails on any diff, so commit `docs/` alongside schema
  or `examples/` changes.

## Acceptance suite

- `.github/workflows/acceptance.yml` runs it every day at 04:00 UTC, on every
  push to `main` and on `workflow_dispatch`, against **production**
  (`vars.FIVENINES_BASE_URL` stays unset), in a dedicated organisation created
  for CI with nothing else in it: slug `s2mdakqn`, id 1902 (created
  2026-12-03). Its plan has to allow everything the suite creates (status
  pages, network devices, MQTT, integrations, workflows, dashboards and their
  public share links).
- That id is enforced, not just documented: `FIVENINES_ACC_ORG_ID` (1902) is set
  in the workflow and defaulted in `GNUmakefile`, and `tf-acc-sweep` refuses a
  key of any other organisation. The workflow's "Confirm the acceptance
  organisation" step (`tf-acc-sweep -check-org`) gates the sweeps and the tests,
  and `make testacc` runs the same check first. Moving the suite to another
  organisation is a commit that changes both. Every sweep and check prints the
  organisation's name, slug and id, so a run's log says which one it touched.
- The key is the repository secret `FIVENINES_API_KEY`: an API token of that
  organisation with **write** scope. Never point it, `make testacc` or
  `make sweep` at any other organisation (and never override
  `FIVENINES_ACC_ORG_ID` to get past the check). To rotate: create a new write-scoped
  token in the CI organisation, `gh secret set FIVENINES_API_KEY -R
  Five-Nines-io/terraform-provider-fivenines`, dispatch a run and watch it go
  green, then revoke the old token.
- GitHub disables a scheduled workflow after 60 days without repository
  activity (state `disabled_inactivity`), and a disabled workflow runs nothing,
  not even on dispatch: the one silence failing closed cannot catch. It
  happened on 2026-11-04. The workflow's `keepalive` job re-enables it through
  the API (`PUT .../actions/workflows/acceptance.yml/enable`, `actions: write`)
  on every scheduled run, which resets the counter without a commit, the way
  liskin/gh-workflow-keepalive does. If it is disabled anyway, check with `gh api
  repos/Five-Nines-io/terraform-provider-fivenines/actions/workflows --jq
  '.workflows[] | {path,state}'` and re-enable with `gh workflow enable
  acceptance.yml -R Five-Nines-io/terraform-provider-fivenines`.
- It fails closed: a missing key is a red run, not a skip. A red run on `main`
  (scheduled, pushed or dispatched there) opens an issue labelled
  `acceptance-failure`, or comments on the open one, with the run link, the
  commit and the failing tests; the next green run on `main` closes it. A main
  run whose suite was cancelled (past its timeout, or superseded while pending)
  and a failed `keepalive` job are reported the same way. The `go test -v`
  output is the run's `acceptance-log` artifact.
- `cmd/tf-acc-sweep` (`make sweep`, `SWEEP_FLAGS=-dry-run` to only list) runs
  before and after the suite. It deletes every resource whose name starts with
  `tf-acc-` and that is over an hour old, across the types the suite creates,
  and nothing else; both guards are constants in `internal/sweep`, not flags.
  The one widening: a webhook named after its URL is the suite's when that URL
  is on `example.com` with a `tf-acc-` path segment (the unnamed-webhook test).
  So every acceptance test names what it creates with
  `acctest.RandomWithPrefix("tf-acc-...")`, and a new resource type in the suite
  is added to `kinds` in `internal/sweep/sweep.go`.
  `internal/provider/acceptance_naming_test.go` fails offline when either is
  missed.
- `TestAccIntegration_mattermostLifecycle` needs a real Mattermost channel:
  creating one posts a "connected" message through its incoming webhook, and
  only a 2xx creates it. It skips unless `FIVENINES_ACC_MATTERMOST_URL` holds
  such a URL (`https://<server>/hooks/<26-char id>`, on a public host); the
  workflow passes the optional repository secret of that name, which is unset
  today. The URL is a credential (whoever holds it posts to the channel), so set
  it with `gh secret set FIVENINES_ACC_MATTERMOST_URL -R
  Five-Nines-io/terraform-provider-fivenines`, never as a variable. Each run
  posts two messages to that channel (the create and the rename's replacement).
- A lane runs the suite on its own branch before READY: push the branch, then
  `gh workflow run acceptance.yml -R Five-Nines-io/terraform-provider-fivenines
  --ref <branch>` and `gh run watch`. Branch runs report no issue (their author
  is watching). The `testacc` job's `acceptance` concurrency group runs one
  suite at a time, since all runs share the one organisation, but GitHub keeps
  only ONE pending run per group and a newer one cancels it: before dispatching,
  check `gh run list -R Five-Nines-io/terraform-provider-fivenines --workflow
  acceptance.yml --status pending` and wait if anything, a main run above all,
  is already waiting. A failure an open issue already owns is commented on that
  issue, not fixed in the lane.

## Releases and versioning

- There is no `VERSION` file and no `CHANGELOG.md`, by design. `.goreleaser.yml`
  reads `{{ .Version }}` from the git tag and generates release notes from the
  commit subjects since the last tag (excluding `^docs:`, `^test:`, `^chore:`).
  Do not create either file — commit subjects are the changelog, so write the
  subject for the person reading the release page.
- Cut a release by tagging: `git tag vX.Y.Z && git push origin vX.Y.Z`. The
  Terraform Registry picks the release up automatically.

## Skill routing

When the user's request matches an available skill, invoke it via the Skill tool. When in doubt, invoke the skill.

Key routing rules:
- Product ideas/brainstorming → invoke /office-hours
- Strategy/scope → invoke /plan-ceo-review
- Architecture → invoke /plan-eng-review
- Design system/plan review → invoke /design-consultation or /plan-design-review
- Full review pipeline → invoke /autoplan
- Bugs/errors → invoke /investigate
- QA/testing site behavior → invoke /qa or /qa-only
- Code review/diff check → invoke /review
- Visual polish → invoke /design-review
- Ship/deploy/PR → invoke /ship or /land-and-deploy
- Save progress → invoke /context-save
- Resume context → invoke /context-restore
- Author a backlog-ready spec/issue → invoke /spec
