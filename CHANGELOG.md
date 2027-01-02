# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## Unreleased

- fix: point dependency-bump PRs at the from-commits changelog path on repos opted into `changelog: from-commits` — the bump commit subject (and PR title) becomes a conventional `fix: update <module> to <version>` naming the bumped modules and `CHANGELOG.md` is not edited; ai_review accepts a conventional commit subject on those repos; repos without the marker keep the deterministic `## Unreleased` writer unchanged

## v0.31.2

- chore: update github.com/bborbe/cqrs to v0.6.22, github.com/bborbe/errors to v1.7.5, github.com/bborbe/http to v1.29.4, github.com/bborbe/kafka to v1.31.1, github.com/bborbe/log to v1.7.13, github.com/bborbe/maintainer to v0.56.2, github.com/bborbe/sentry to v1.11.5, github.com/bborbe/service to v1.12.6, github.com/bborbe/vault to v0.13.2, github.com/onsi/ginkgo/v2 to v2.41.1, github.com/onsi/gomega to v1.47.7, github.com/prometheus/common to v0.75.0

## v0.31.1

- fix: route every `gh` CLI call in `pkg/gh_cli.go` through a bounded rate-limit retry (`ghRetryMaxAttempts` 3 total attempts, `ghRetryMaxWait` 30s per wait) that follows the wait or reset time GitHub reports and logs `gh retry attempt=<n> wait=<duration>` / `gh retry succeeded attempt=<n>` at `V(0)`, so a rate-limited `gh` invocation no longer ends the agent's work item

## v0.31.0

- feat: label `github_api_rate_limited_total` with the rate-limit class returned by the shared `bborbe/http` classifier (`primary`, `secondary` or `unclassified`) instead of hard-coding `unclassified`, reading and restoring the response body so the caller still reads it

## v0.30.7

- fix: accumulate the previously pushed github_api_* counter values before the run-once Pushgateway push, so increase() counts each run instead of reading a flat series

## v0.30.6

- fix: fleet scan runs the dedicated scanner targets (`vulncheck`, `osv-scanner`, `trivy`) when a repo defines them instead of the aggregate `precommit`/`check` gates, falling back to the gate targets when none is defined — `precommit` also runs go mod tidy, format, generate and the whole test suite per repo, which dominated the nightly run and pushed it past its 3h deadline once the fleet-scan GOCACHE was capped at 3 GB

## v0.30.5

- docs: name the release-triggered auto-build as the normal image path in README and design, with the manual arms as scratch/dev fallback

## v0.30.4

- refactor: switch vault domain types from github.com/bborbe/vault-cli/pkg/domain to github.com/bborbe/vault/pkg/domain and bump github.com/bborbe/agent to v0.159.1

## v0.30.3

- chore: declare dockerhub + internal destinations for release-triggered image builds

## v0.30.2

- docs: name the new code folder in README and docs

## v0.30.1

- fix: push the per-run registry under a per-lane Pushgateway job name instead of a `Grouping("service", …)` label — the `github_api_*` counters already carry a `service` label, so the grouping label collided with it and the pushgateway client failed the whole push ("already contains grouping label service"), leaving no `github_api_*` series for any of the four agent lanes. The job name (`agent_job_<service>`) now separates the lanes, matching `github-update-go-watcher`.

## v0.30.0

- feat: add github_api_calls_total and github_api_rate_limited_total per-caller counters for the REST transport and the gh exec boundary, stamped with SERVICE_NAME and CLUSTER, and group Pushgateway pushes by service

## v0.29.4

- fix: add `shellcheck` to the image's runtime `alpine` stage. A target repo's `make precommit` may lint its shell scripts — `bborbe/github-dark-factory-agent`'s `Makefile.precommit:15` runs `shellcheck -S warning hack/*.sh` — and the image carried no shellcheck, so the gate died with `/bin/sh: shellcheck: not found` (exit 127) and every repo that lints shell scripts was un-bumpable by `github-update-go`. `alpine:3.23` ships shellcheck 0.11.0, which passes that gate at `84dd209` (`rc=0`); 0.12.0 reports four pre-existing `hack/build-cluster.sh` findings (`rc=1`), so a base bump past 0.11 needs those fixed or shellcheck pinned

## v0.29.3

- fix: inherit the merged trivy cells a continuation row renders blank, instead of reading an empty `FixedVersion` and classifying a fixable advisory as unfixable. trivy draws one library cell across every CVE it reports for that library and merges the Status / Installed / Fixed cells the same way, so the second and later CVEs parse with all three columns empty — measured 2026-12-10, 32 `github-update-go` records marked CVE-2026-97047 `"action": "park"` with `fixed_version=` empty while the same row's CVE-2026-97044 carried `0.64.0`. The carry-forward is gated on the blank package cell, so a real no-fix row — its own package, status `affected`, only the fixed column empty — keeps its empty `FixedVersion` and the fix cannot invent a patched version
- chore: bump `golang.org/x/net` v0.63.0 → v0.64.0. This repo's own `make trivy` gate was failing on CVE-2026-97044 and CVE-2026-97047 against that dependency, so the parser that reads the advisory was itself one of the records it mis-parsed

## v0.29.2

- chore: update Go to 1.27.5 and github.com/bborbe/agent to v0.151.0, github.com/bborbe/cqrs to v0.6.19, github.com/bborbe/errors to v1.7.2, github.com/bborbe/http to v1.29.0, github.com/bborbe/kafka to v1.30.5, github.com/bborbe/log to v1.7.11, github.com/bborbe/maintainer to v0.53.0, github.com/bborbe/sentry to v1.11.2, github.com/bborbe/service to v1.12.3, github.com/bborbe/time to v1.27.31, github.com/bborbe/vault-cli to v0.207.1, github.com/onsi/ginkgo/v2 to v2.36.0, github.com/onsi/gomega to v1.45.0

## v0.29.1

- fix: fail the run closed when the task carries no usable `task_identifier` — absent, non-string, empty, or not a canonical UUID — instead of omitting the PR body's `Task:` line and opening the PR anyway. That silent omission is what put 32 of the 67 unbound open `bborbe` PRs into the population from this one fleet (measured 2026-12-04), each of them indistinguishable from an unattributed ad-hoc PR. The check runs immediately after `extractFrontmatter`, before any clone/update/gate work, so an unusable id costs seconds rather than a full update cycle; it reports its own `missing_task_identifier` category so the fleet's failures read as one cause, and it names the frontmatter keys it *did* receive so an empty read routes to the right repo instead of staying a mystery. `buildPRBody` now emits the line unconditionally, and the unit fixture's derived `task_identifier` is a UUIDv5 rather than a `file.go-123` slug so the new validation holds across every execution spec

## v0.29.0

- feat: read the GitHub REST API base from `GITHUB_API_BASE_URL` in the fleet lister/file fetcher, the maintainer-config fetcher and the GH token preflight, so a rate-limit probe can point all of them at a stub (`http://api.github.com:8080/`) without changing the request shape; unset, every client still uses `https://api.github.com` and behaviour is unchanged

## v0.28.4

- fix: stamp `targetVault` on every fleet-scan `CreateCommand` from the lane's `TARGET_VAULT` env — the controller writes a create-task command only when it names a vault, so an unstamped command was consumed and silently dropped, leaving a run that logged `filed=2` with nothing reaching the vault and the canary count unable to move
- fix: exit non-zero when a fleet scan emits no `scanned=` line — a Job that exits 0 having scanned nothing is invisible to the missed-night alerting, so a silent no-op is now a failed Job; the result is delivered before the exit, so the vault record still carries the failure, and `scanned=0` still logs the line and stays a success
- fix: bump `bborbe/agent` v0.141.0 → **v0.145.1**, the first release whose Kafka delivery path stamps `last_result_status` (v0.145.1's entry is "stamp `last_result_status` on the Kafka delivery path too", together with the `SetFrontmatterField` whole-key match that makes the write land) — without it `agent-task-executor` cannot tell a finished run from a no-op, re-drove the record until `park_redrive_cap`, then parked it back to `phase: planning` / `status: hold` and re-armed the `UnreachablePhase` alert on every night; pinned to the lowest carrying version rather than the newest so the diff carries no unreviewed change, and a new delivery test pins the stamped value so the claim and the code cannot drift again

## v0.28.3

- fix: route the four GitHub HTTP clients (fleet lister/file fetcher, maintainer-config fetcher and its test seam, and the GH token preflight) through `bborbe/http`'s rate-limit-aware retry round tripper so a throttled 403/429 is retried with the response's `Retry-After`/`X-RateLimit-Reset` delay instead of ending the work item, bounding each wait at one second so the five default attempts stay inside the 10- and 15-second client timeouts

## v0.28.2

- fix: read `git cat-file -e`'s real absent signal in `FileExistsAtRef` — it exits **128** (not 1) for a missing path, so v0.28.1 still aborted `ai_review` with `read base CHANGELOG failed` on a base with no `CHANGELOG.md`; 128 now maps to "absent" only when stderr is absence-shaped (`does not exist in` / `exists on disk, but not in`), so a broken ref or non-repo stays an error instead of silently reading as "no CHANGELOG"

## v0.28.1

- fix: emit the vault task UUID as a `Task: <uuid>` line in every PR body so the required `task-link` check passes on lane-opened PRs
- fix: treat an absent base `CHANGELOG.md` as an empty base header set in `ai_review` (probe with a new `FileExistsAtRef` / `git cat-file -e` seam) so a main-default repo with no CHANGELOG is not rejected for a file the agent creates by design, while a genuine git read failure still fails closed
- fix: exclude untracked build artifacts from the commit set (`ChangedFiles` now skips untracked files that are not `CHANGELOG.md`, `go.mod` or `go.sum`) so a repo with no `.gitignore` yields a source-only diff instead of committing a compiled binary

## v0.28.0

- feat: add the `github-fleet-scan` task type and the first half of the nightly fleet scan — a deterministic, LLM-free step enumerates the allowlisted repositories through a paginated GitHub lister, gates each on `repoallowlist` membership, `go.mod` presence/parsability and `goUpdate.autoUpdate` consent, clones each survivor, runs its gate targets, records the firing (unsuppressed) advisory IDs, and writes a `## Fleet Scan` report carrying `scanned_at` and `scanned`; rate limits fail the run naming the repo and count, per-repo clone/gate failures are skips, and the new task type is registered alongside the existing four without changing their behaviour
- feat: add the withdrawn-only stale-ignore family to the nightly fleet scan — for each repo in the stale population, classify its already-loaded suppressed advisory IDs with the existing `IgnoreClassifier`, keep only `stale`/`withdrawn` verdicts, and record them as `stale_ids` on the per-repo `## Fleet Scan` report; a repo with no suppressions or outside the stale population never calls the classifier, and the scan never removes a suppression itself
- feat: publish the nightly fleet scan's findings as controller tasks — build one `CreateCommand` per (repo, family) with the retired watchers' frozen v5 UUID namespaces and verbatim seed formats (deduped sorted IDs for vuln-drift, sorted-but-not-deduped IDs for stale-ignore), share the watchers' envelope across both families, validate every command, and file them through a `ScanTaskStore` seam that skips identifiers the store reports present; a second run over an unchanged fleet files nothing and logs `scanned=N filed=0 already_recorded=M`, while a lookup or publish failure fails the run naming the filed count; the Kafka store gets its own producer and closer in `main.go`, and local mode logs the intended commands instead of publishing

## v0.27.0

- feat: run a vuln-scoped task in targeted mode keyed on the task's `vulns` list — a non-empty list (written by `github-vuln-watcher`) is parsed and validated in Go before any gate target runs, skips the deterministic `go get -u ./...` sweep so the PR carries only the modules behind the listed advisories, renders a third SKIPPED prompt section naming the IDs and carrying `never widen`, keeps `advisory` precedence when both blocks are present, and fails closed on a malformed list or a red gate instead of widening to a full update; planning also stops treating stale non-vulnerable dependencies as work on a vuln-scoped task

## v0.26.1

- chore: remove stale vulnerability ignore IDs that no longer apply (govulncheck, trivy)

## v0.26.0

- feat: classify operator-approved vulnerability ignores against OSV and the repository's `go.mod` — adds an injectable OSV fetcher (10-second per-request timeout, 60-second classification budget, 404 alias resolution through the Go vulnerability index) and a three-outcome verdict (`stale`, `legitimate`, `unresolved`) covering withdrawn records, package absence, version-affected ranges, local-path `replace` and `exclude` unresolvability, and stdlib directives, with every transport, parse or graph failure recorded as `unresolved` so no suppression is ever removed on a failure
- feat: remove OSV-proven-stale ignores from every surface in the update PR — planning records each ignore's verdict on `## Plan` (Go overwrites any model-emitted value), execution deletes each `stale` entry from `VULNCHECK_IGNORE` (Makefile / Makefile.precommit), `.trivyignore` and `.osv-scanner.toml` before the gate run and lists the actually-removed IDs in the PR body, stale-ignore removal counts as work under every update scope, and alias resolution reads `vuln.go.dev/index/vulns.json` as the flat advisory list it actually serves, so a merged CVE/GHSA alias resolves to its `GO-*` record even when the package has already left `go.mod`

## v0.25.0

- fix: stop resolving the bump target to the image's own toolchain, and stop recording a run that cannot reach the target as `completed` — `resolveTargetGo` now falls back to the repo's own `go.mod` directive (latest patch of its minor line, from the release index) instead of `runtime.Version()`, so a stale image can no longer declare a one-patch-behind repo "already current"; both no-work terminals now end `Failed`/`human_review` with a `target_unreachable` reason naming the repo directive, the image toolchain and the resolved target when the toolchain sits below a target the repo still needs, and the toolchain value moved behind a `toolchainVersion` seam so specs can pin it

## v0.24.0

- feat: resolve each repo's real default branch instead of assuming `master` — `ResolveDefaultBranch` now returns the branch name alongside the tip SHA and accepts any default branch (not only `refs/heads/master`), the PR opens against that branch, and the CHANGELOG / workflow-regeneration / base-`go.mod` comparisons read `origin/<default>`; adds a repo-targeting `--dry-run` (`run-task --dry-run --repo owner/name`) that resolves the default branch and exits before any clone, commit, push or PR

## v0.23.0

- feat: add a `check-task-link` gate that fails a PR whose body carries no `Task: <task_identifier>` line, and install a pinned, checksum-verified Trivy release so `test` stops failing on the retired keyring helper

## v0.22.6

- fix: parse `.maintainer.yaml` leniently so a field this binary's pinned `maintainerconfig` does not define — e.g. `dockerBuild.pushSecret` / `dockerBuild.deadlineSeconds`, as in `bborbe/go-skeleton` — no longer aborts the planning step with `invalid_config` before the Go-target decision; unknown fields inside a known namespace are ignored, matching the github-release watcher's parser, and the regression is covered by a fetcher round-trip and a planning-step test that reaches the inspection call

## v0.22.5

- fix: never park a finding that carries a populated `fixed_version` — `reclassifyFixableParks` moves such a finding onto the bump path before the park decision, reading the captured scanner table as authoritative (falling back to the plan field), so a stdlib advisory is no longer labelled `unfixable findings` while the message quotes the version that clears it; for a stdlib finding it also corrects the package (the model routinely records it against the repo's own main module), normalizes the scanner's `go1.27.4` form to semver, and records the `go_bump` that reaches the fix — which execution now consumes by bumping the directive to the higher of `## Target Go` and `go_bump.to`, and no longer runs `go get` for a `stdlib` finding; `ScannerTable.Row` now prefers a duplicate row that carries a fixed version, and a model `needs_input` that existed only because of a now-reclassified park is cleared; the planning prompt states the same single condition (populated `fixed_version` ⇒ fix, reachability notwithstanding), and the park message names the bump as the alternative to a suppression

## v0.22.4

- fix: target the latest published patch for the minor line CI installs, instead of the image toolchain — the planning and execution prompts now resolve the baseline from the workflow's `setup-go`/`go-version-file` step and read the bump target from the Go release index, so a repo whose `go.mod` already equalled the pod's Go no longer reports `no_update_needed` while its `vulncheck` fails on a stdlib CVE a later patch fixes; the image toolchain stays the fallback where no such step exists

## v0.22.3

- chore: update Go to 1.27.4 and github.com/bborbe/agent to v0.141.0, github.com/bborbe/time to v1.27.28, github.com/bborbe/vault-cli to v0.192.1

## v0.22.2

- chore: track prompts/in-progress so the dark-factory worktree lane can save prompt metadata

## v0.22.1

- chore: update github.com/bborbe/agent to v0.140.0, github.com/bborbe/kafka to v1.29.13, github.com/bborbe/log to v1.7.8, github.com/bborbe/maintainer to v0.51.2, github.com/bborbe/service to v1.11.3, github.com/bborbe/time to v1.27.27, github.com/bborbe/vault-cli to v0.192.0, golang.org/x/mod to v0.43.0

## v0.22.0

- feat: add a cluster build arm to `make build` — `BUILD_TARGET` defaults to `local`, which keeps today's `docker build` guarded by `check-version-tag` and `check-go-mod`; any other value dispatches to `hack/build-cluster.sh`, which renders `hack/build-job.yaml` and builds the named `REF` as a Kubernetes Job pushing `docker.io/bborbe/github-update-go-agent:<VERSION>`, refuses unless `VERSION` is caller-supplied, and makes `upload`, `clean` and `buca` local-only. Adds the five `hack/` helpers copied unmodified from `agent-task-executor` and `go-skeleton`, and switches the Dockerfile from `-mod=vendor` to `-mod=mod` (with `vendor` in `.dockerignore`) so a clone without `vendor/` builds.

## v0.21.13

- chore: restate the do-not-merge contract in the gate workflow

## v0.21.12

- chore: update github.com/bborbe/agent to v0.138.0, github.com/bborbe/errors to v1.6.6, github.com/bborbe/kafka to v1.29.11, github.com/bborbe/log to v1.7.6, github.com/bborbe/maintainer to v0.51.0, github.com/bborbe/sentry to v1.10.7, github.com/bborbe/time to v1.27.25, github.com/bborbe/vault-cli to v0.186.1, github.com/onsi/ginkgo/v2 to v2.34.0

## v0.21.11

- fix: **every record routed into `human_review` now carries a human owner.** This binary reaches that phase from three call sites — the `ai_review` approval (`steps_review.go`), the malformed-`.maintainer.yaml` failure in planning (`steps_planning.go`), and the build-fix review hand-off (`steps_fix_review.go`) — and none of them wrote an `assignee`. The controller's `human_review` chokepoint then clears whatever the record had, so a record whose PR was still open sat in neither the human's queue nor any agent's; measured 2026-10-31, **9** open `github-update-go` records were parked that way. A single wrapper step (`NewHumanReviewOwnerStep`) around the two phase bodies that can reach that phase stamps `HUMAN_REVIEW_OWNER` as the `assignee` on any result whose `NextPhase` is `human_review`, so a new routing site added inside a step is covered automatically; every other result passes through untouched. It also writes `assignee_reassigned_by`, without which agent-task-controller's operator-owned-assignee guard keeps the on-disk agent assignee and discards the stamp — a silent no-op that looks correct in review. `HUMAN_REVIEW_OWNER` unset disables the stamp and logs a startup warning: no person's name is hard-coded, and the deploy supplies the value. The value is read in **both** entry points (the pod in `main.go` and `cmd/run-task`) and handed to the factory, which is the only channel the wrapper sees; without that hand-off the owner resolves empty and the whole stamp is a no-op — the defect `bborbe/github-pr-review-agent` shipped in #61 and needed a follow-up commit to fix. A value that is not a valid GitHub login — wrong charset, a `[bot]` suffix, or longer than GitHub's 39-character limit — is rejected and warned about at startup rather than written into task frontmatter, where it would corrupt the YAML the controller parses; an over-long value matters specifically because it would be stamped and then never match the controller's `HUMAN_ASSIGNEES` set. A **composition test** asserts the wrapper is applied to every phase body the factory actually composes: a direct wrapper test passes while the wrapper is never wired in, which is exactly how #61 shipped. The controller half (retaining a configured human at the chokepoint) already ships — `HUMAN_ASSIGNEES` is set on the prod controllers — so this stamp is retained on the next result write rather than wiped.

## v0.21.10

- docs: record the fan-out rule in `agent/docs/common-problems.md` — a no-fix rationale is **per-repo, never per-batch**. The same advisory appearing in many repos does not make one sentence true for each: whether the module is present at all, and at which version, differs per repo, so the park message must state that repo-level fact rather than repeat a batch rationale. Measured failure (2026-10): one ignore rationale — *"containerd v1.7.36, no fix available"* — was stamped across 25 PRs while **no repo had v1.7.36**; 17 carried `containerd/v2 v2.3.3`, which GO-2026-6791 affects and v2.3.4 fixes, so those were fixable rather than parkable, and 8 carried no containerd at all. The entry gives the one-command check (`go list -m all | grep -i <module>`) and the rule that an empty result means the finding does not apply to that repo.

## v0.21.9

- perf: remove the Go module + build-cache pre-warm from the image, dropping it from **3.71 GB to 418 MB** (largest layer 265 MB, was two ~1.64 GB blobs). v0.21.1 introduced that layer and recorded it as costing 4.09 GB while **never reaching a production Job** — every fleet sets `GOMODCACHE`/`GOCACHE` over a PVC, so Go never read the baked cache — and as "slated for removal". This is that removal; the behaviour returns to pre-v0.21.1, where `go run <tool>@<ver>` compiles on a cold cache. Beyond the size, the layer made the image **unpushable**: two ~1.6 GB blobs could not be uploaded to the registry from a normal connection (repeated stalls across two independent uploaders) while a sibling image's 295 MB and 211 MB blobs completed fine. Removed the `tools.env` copy and the `ENV HOME` that existed only to place the cache; the final stage still sets `HOME`.

## v0.21.8

- chore: update github.com/bborbe/agent to v0.133.0, github.com/bborbe/cqrs to v0.6.15, github.com/bborbe/kafka to v1.29.2, github.com/bborbe/service to v1.11.2, github.com/bborbe/time to v1.27.19, github.com/bborbe/vault-cli to v0.184.0

## v0.21.7

- fix: update github.com/bborbe/agent to v0.132.5 so the result deliverer stops restoring a stale phase. A result that advances no phase no longer republishes the Job-start phase over a park: the Kafka payload omits `phase` on those branches, so the controller's on-disk-first merge keeps the on-disk value, and the file deliverer carries the on-disk phase forward. Closes the prod-vs-sun duplicate class measured on v7.

## v0.21.6

- chore: update github.com/bborbe/agent to v0.131.0, github.com/bborbe/cqrs to v0.6.14, github.com/bborbe/errors to v1.6.5, github.com/bborbe/kafka to v1.29.1, github.com/bborbe/log to v1.7.5, github.com/bborbe/maintainer to v0.50.14, github.com/bborbe/sentry to v1.10.6, github.com/bborbe/service to v1.11.1, github.com/bborbe/time to v1.27.18, github.com/bborbe/vault-cli to v0.183.0

## v0.21.5

- fix: git and gh subprocesses now inherit the proxy variables (`HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` and their lowercase spellings) when set, alongside `HOME`, `PATH` and (for gh) `GH_TOKEN`. Both env allowlists carried only `HOME` and `PATH`, so every clone, fetch, `ls-remote` and push — and every `gh pr create` / `pr list` / `pr view` / `run view` / `api` call — connected directly and was refused in a proxy-only namespace (`Failed to connect to github.com:443 after 2 ms`) while the rest of the pod reached the network through the proxy. The allowlists stay explicit — no other pod variable reaches git or gh — and tests assert an unrelated secret-shaped variable is not passed through.

## v0.21.4

- fix: the salvage path (Claude sub-call failed, gates green) opens its PR at the deployment's configured `PR_TARGET` instead of forcing draft. A forced draft on a `PR_TARGET=ready` deployment stranded the PR twice over: the PR watcher skips drafts, and `ai_review` failed it with `pr draft-ness mismatch: observed draft=true, configured target=ready`, so nothing ever marked it ready. The stated reason for forcing draft — a possibly missing CHANGELOG bullet — no longer holds: `EnsureChangelog` runs inside `commitPushAndOpenPR` on every path, salvage included. `commitPushAndOpenPR` drops its target parameter and always uses the configured target, so the normal, salvage and adopt paths can no longer diverge.

## v0.21.3

- chore: `agent/docs/common-problems.md` § 1 now names golangci-lint `v2.14.0` as the known-good floor for Go 1.27 and lists `v2.13.1` as broken. The old `v2.13.1+` claim told the in-pod agent its pin was already checked, so it did not self-heal a repo failing `precommit` with `export data version 5 is greater than maximum supported version` — and `v2.13.1` genuinely fails on Go 1.27.3. Verified at `v2.14.0`: `make precommit` exits 0 with `0 issues.` on `bborbe/github-dark-factory-watcher` and `bborbe/mantra-watcher` inside this image. § 3's stale-pinned-ref example was updated to match.

## v0.21.2

- fix: the pushed-branch adopt guard opens the PR at the deployment's configured `PR_TARGET` instead of always forcing draft. `ai_review` compares the PR it finds against that target, so a `PR_TARGET=ready` deployment rejected its own adopted PR with `pr draft-ness mismatch: observed draft=true, configured target=ready`, and the task ended `failed` one stage after recovering from a lost claim. The salvage path still forces draft — a salvaged branch's green gates do not prove the CHANGELOG bullet landed — and the residual case (a salvage-origin branch adopted after a crash opens at the configured target) is accepted.

## v0.21.1

- perf: pre-warm the Go module + build cache in the image for every scanner the repo gates invoke via `go run` at a `tools.env` pin (go-modtool, goimports-reviser, golines, golangci-lint, govulncheck, osv-scanner, addlicense, counterfeiter, ginkgo). Repo gates run each scanner as `go run <tool>@<ver>`, which on a cold pod downloaded and compiled every tool per Job — the planning baseline gates took a median 4.3 min over 73 sun Jobs. The cache is baked in at `HOME=/home/claude` and, measured in the image itself, a repo pinning the canonical version gets a cache hit (0–2 s per tool, no `go: downloading`, vs 17 s + 3 downloads for `addlicense` alone on an empty cache). It does not reach production Jobs today: every fleet sets `GOMODCACHE`/`GOCACHE` over a PVC, so the image cache is never read, and the layer is slated for removal. A repo pinning a different version misses the cache and behaves as before. Versions are read from `tools.env` in the Dockerfile, so there is no second copy of the pins. A failed download or compile fails the image build (`go install` under `set -e`), so a bad pin cannot ship a silently cold cache. Cost: the warm layer adds 4.09 GB (2.4 GB modules + 1.5 GB build cache), taking the image from ~1.2 GB to ~5.3 GB — pulled once per node per tag. Adds `docs/measure/` (`phases.py`, `cap.sh`) to re-measure per-phase Job timings from captured pod logs.
- fix: execution adopts an already-pushed `fix/update-go-<ref>` branch with no PR and opens a draft PR from it instead of re-pushing (lost claim between push and PR create; also vuln-fix runs)

## v0.21.0

- fix: image runs as non-root uid 1000 so target-repo tests that expect a read-only directory to refuse writes pass as they do in CI
- docs: OAuth setup chowns the credentials PVC to uid 1000; migration note for existing root-owned PVCs

## v0.20.0

- feat: execution sub-call runs build + targeted tests only; a red deterministic gate gets one bounded Claude repair attempt before failing

## v0.19.5

- chore: update github.com/bborbe/agent to v0.112.0, github.com/bborbe/kafka to v1.28.4, github.com/bborbe/sentry to v1.10.5, github.com/bborbe/vault-cli to v0.177.0

## v0.19.4

- chore: bump the build image's Go toolchain from 1.27.2 to 1.27.3 (`Dockerfile` `FROM …/golang:1.27.3`) and the `go` directive to match. `targetGoVersion()` returns `runtime.Version()`, so the image's Go **is** the version this agent plans every repo against — until the published image carries 1.27.3, every update-go task is planned against 1.27.2 and `GO-2026-6809` (fixed in v1.27.3) stays unaddressed no matter what the task says.

## v0.19.3

- fix: planning failures now report a parsed one-line reason instead of dumping the raw stream-json tail. `planningRunner.Run` joined the bounded raw tail (`{"type":"assistant",…}` events, ` | `-separated) straight into `claude CLI failed: %s`, so a task's `## Failure` entry was unreadable JSON and the cause had to be recovered by hand — on the Go 1.27.2 rollout, 118 update-go tasks carried exactly that. It now calls agent-lib's exported `claude.FailureReason` (bumped `github.com/bborbe/agent` v0.103.1 → v0.104.1), which recognizes a `result` marked `is_error`, a rejected `tool_result`, a CLI `error` event and an `api_retry` storm, and falls back to the raw tail whenever a line is not a stream-json event — so a diagnostic it did not anticipate still reaches the operator. Redaction is applied here (`git.RedactToken`) because agent-lib's parser is deliberately redaction-free, so each caller owns its own policy.

## v0.19.2

- chore: update github.com/bborbe/agent to v0.103.1, github.com/bborbe/cqrs to v0.6.12, github.com/bborbe/errors to v1.6.3, github.com/bborbe/kafka to v1.28.3, github.com/bborbe/log to v1.7.4, github.com/bborbe/maintainer to v0.50.12, github.com/bborbe/sentry to v1.10.4, github.com/bborbe/service to v1.11.0, github.com/bborbe/time to v1.27.17, github.com/bborbe/vault-cli to v0.174.0, github.com/onsi/ginkgo/v2 to v2.33.1, github.com/onsi/gomega to v1.44.0, github.com/prometheus/client_golang to v1.25.0, golang.org/x/mod to v0.42.0

## v0.19.1

- fix: install `openssl` in the agent image, so a target repo whose gate shells out to the `openssl` CLI can pass `make precommit`. `bborbe/agent-claude`'s vendored `scripts/git_credential_github_app_test.py:37` runs `subprocess.run(["openssl", "genrsa", "2048"])`, and the image carried python3/make/git/gh/jq/column/trivy but **not** `openssl` — so every gate run died at the `python-test` target with `FileNotFoundError: [Errno 2] No such file or directory: 'openssl'` (exit 2), the run reported failed, and the dispatcher re-ran it forever against the single job slot. ⚠️ **The sibling image had this fixed five days earlier, and it did not help:** `agent-claude#38` added `openssl` to the *agent-claude* Dockerfile (2026-10-09), but the gate runs in **this** agent's container, so the two Dockerfiles drift independently. Also corrects `docs/design.md` §7.3, whose tooling list asserted the image "needs only **trivy** (system binary), `jq`, `column`" — an assumption now falsified three times (`npm`/bborbe-backup, X11 headers/bborbe-beactive, `openssl`/bborbe-agent-claude).

## v0.19.0

- fix: **Go 1.27.2 now passes `make precommit`.** The standalone `errcheck:` and `gosec:` targets are both retired and dropped from `check:`, and both linters now run embedded in golangci-lint, which `.golangci.yml` already enabled. `GOLANGCI_LINT_VERSION` moves v2.13.1 → v2.14.0, the `go` directive and `Dockerfile` move to 1.27.2, and `golang.org/x/net` moves v0.58.0 → v0.60.0. ⚠️ **Neither target was repairable, which is why both are removed rather than repointed.** `go run github.com/kisielk/errcheck@v1.20.0` and `go run github.com/securego/gosec/v2/cmd/gosec@$(GOSEC_VERSION)` each build in their **own** module context, pinning a `golang.org/x/tools` reader that stops at export-data version 4 while the 1.27.2 toolchain emits version 5, so each dies with `internal error: package "X" without types was imported` at any `go.mod` directive. Dropping the `@$(ERRCHECK_VERSION)` pin does not rescue it either: `precommit` runs `ensure` → `go mod tidy` first, and tidy strips a require nothing imports. ⚠️ **Coverage is preserved, not traded away.** `.golangci.yml` gains `settings.errcheck.exclude-functions` carrying the retired target's `-ignore '(Close|Write|Fprint)'` list, and `settings.gosec.excludes: [G104]` carrying `-exclude=G104`. The `go` directive bump is load-bearing rather than tidy: it is what clears the nine `stdlib@v1.27.1 -> v1.27.2` advisories that `osv-scanner` reports, and it could not move while the standalone targets ran. Also bumps `osv-scanner` v2.3.1 → v2.6.0: the pinned v2.3.1 panics during call-graph analysis in `golang.org/x/tools@v0.38.0/go/ssa`, and v2.6.0 carries a fixed x/tools.

## v0.18.4

- fix: keep the CI log's tail (not its head) in the build-fix diagnosis evidence and prefix a marker naming the dropped-line count, so a build-fix planning run on a red build receives the failing step's error output instead of runner provisioning (`truncateToLines` in `pkg/gh_cli.go` documented a "diagnosis-sized log tail" while returning the first 200 lines)

## v0.18.3

- fix: give every spec a unique `task_identifier`, so `setupWorkdir`'s `RemoveAll` can no longer delete another spec's clone. Four fixtures shared the literal `test-task-1` (`steps_planning_test.go`, `steps_execution_test.go`, `steps_review_test.go`, `factory/factory_test.go`), and `setupWorkdir` derives its `/tmp` path from that identifier, so specs running concurrently destroyed each other's workdir — surfacing as `needs_input` where `failed` was expected, `clone failed: … invalid argument`, and a panic. Serial runs could never lose that race, which is why `make test` stayed green while `ginkgo -procs=N` failed 8 of 328 specs. Two specs also hardcoded the shared `/tmp/github-update-go-test-task-1` path; both now derive it from the spec's own identifier

## v0.18.2

- fix: skip the deterministic `go get -u ./...` bulk sweep on an advisory-driven task, so the targeted `go get <pkg>@<fixed_version>` is the whole bump and the go.mod diff stays readable as "this advisory is fixed". The sweep runs before the model call and takes every module to @latest — a superset of the advisory's `fixed_version` whenever a newer release exists — which made the targeted pin that followed a no-op or a downgrade. Observed 2026-09-18 on the first real octopus-dev cycle: `Seibert-Data/test-dev` PR #20 bumped `golang.org/x/text` v0.3.0 → v0.42.0 while the plan named `fixed_version: v0.3.7`/`v0.3.8`, violating the goal's Fixed-Version discipline

## v0.18.1

- fix: name the failing step in every failure `Message`, so the controller's `## Failure` entry on the task is triageable without reading pod logs. Each message previously described only the condition (`invalid .maintainer.yaml: …`, a bare redacted error) and left the reader to infer which step produced it; planning, execution, ai_review, and the gh-token preflight now prefix their step, matching the build-fix steps' existing `failFix` shape

## v0.18.0

- feat: ingest one externally-supplied advisory from the task's `advisory` frontmatter — planning validates it in Go and admits it into the findings table as a row labelled `external:<source>` (deduped against scanner rows by non-empty fixed version), and ai_review verifies the advisory's package resolves to an installed version at or above its `fixed_version` in the branch's module graph, failing closed when the version is undeterminable

## v0.17.13

- fix: bump build toolchain to Go 1.27.1 (Dockerfile `golang:1.27.0` → `1.27.1` + go.mod). **This is the fleet-bump unlock**: `targetGoVersion()` returns the image's baked Go (`runtime.Version()`), so the agent was reporting "Go toolchain already at 1.27.0" and never bumping repos to 1.27.1. Rebuilt on 1.27.1, the agent's next cycle bumps the whole fleet.

## v0.17.12

- fix: `runInspection` now classifies Go test-timeout hangs in the empty-on-error gate escalation — a `test timed out` signature in the captured output is named in the `NeedsInput` headline instead of the generic "no parseable findings" form (a hung gate and a fast lint error previously produced byte-identical escalations); non-timeout failures keep the generic message unchanged

## v0.17.11

- fix: repoint `DOCKER_REGISTRY` default off the dead `docker.quant` host to `docker.prod.nuke.benjamin-borbe.de:443`

## v0.17.10

- fix: `chainFrontmatter` now emits `ref` (the episode SHA) on chained `github-update-go` tasks — the updater's `requiredFrontmatterFields` (`repo`, `clone_url`, `ref`) previously rejected every chain-emitted task with `required frontmatter field missing: ref`, leaving the task in `## Failure` and re-dispatching pointlessly (observed on the bborbe/http `c052eef` chain, 2026-09-03; unblocked live by a hand-patched ref, proving the fix shape)

## v0.17.9

- chore: update github.com/bborbe/vault-cli to v0.121.0

## v0.17.8

- chore: update github.com/bborbe/agent to v0.85.1, github.com/bborbe/cqrs to v0.6.10, github.com/bborbe/errors to v1.6.0, github.com/bborbe/kafka to v1.25.11, github.com/bborbe/maintainer to v0.50.4, github.com/bborbe/sentry to v1.10.0, github.com/bborbe/service to v1.10.10, github.com/bborbe/time to v1.27.11, github.com/bborbe/vault-cli to v0.120.0, github.com/onsi/gomega to v1.43.0

## v0.17.7

- fix: the build-fixer's planning phase no longer crashes `parseFixPlan` when the diagnosis model answers in prose — parsing now routes through the shared `parseJSONResponse` extraction (prose-prefixed and fenced JSON verdict blocks are recovered; observed on bborbe/http 2026-09-02, episode `c052eef`, `invalid character 'B' looking for beginning of value`). A model output with no usable verdict now escalates to `needs_input` with a readable reason instead of `## Failure` with an opaque unmarshal error, and the diagnosis prompt now states the injected evidence is the complete set — no clone/gh/web access is attempted, ending the denied-tool retry loop

## v0.17.6

- fix: the build-fixer's `chain_update` chain emitter no longer closes its sarama sync producer — main's cleanup is now the single close owner. The emitter previously closed the producer and main's cleanup closed it again; sarama v1.60.2's `AsyncClose` is not idempotent, so the second close panicked with `send on closed channel` in `asyncProducer.shutdown` (async_producer.go:1653) after the result was delivered, making every `chain_update` build-fix Job exit `Error` instead of `Completed` (observed on pod `build-fix-agent-68a7f962-20260902121539-g84hn`, nuke-prod, 2026-09-02). Adds a regression test pinning the single-close-owner contract and bumps `golang.org/x/crypto` to v0.56.0 (GO-2026-6354, GO-2026-6355) to clear the vulncheck gate

## v0.17.5

- fix: the build-fixer's `chain_update` path now emits the chained `github-update-go` task title in the frozen `Update Go <owner>-<repo> <sha[:7]>` dash form instead of `Update Go <owner>/<repo> at <sha>` — `task.CreateCommand.Validate` rejects `/` in a title, so every chain emit previously failed with `title contains forbidden character '/'` and left a correctly diagnosed repo with no updater task (observed on bborbe/http 2026-09-02, episode `c052eef`)

## v0.17.4

- fix: a planning gate target that exits non-zero with zero parseable findings now parks the task with `needs_input` naming the broken target and exit code instead of publishing `failed` — the controller clears assignee and the executor no longer re-spawns the identical broken run, ending the unbounded Job respawn loop on repos with broken Makefile targets (observed on bborbe/kafka-maxscale-cdc-connector 2026-08-30: 26 Jobs in ~30 minutes)

## v0.17.3

- fix: add X11 development headers (`libx11-dev`, `libxtst-dev`, `libxkbcommon-dev`, `libxinerama-dev`, `libxcursor-dev`) to the runtime image so repos depending on `github.com/go-vgo/robotgo` can compile in-pod. Without them `go test` fails at `X11/Xlib.h: No such file or directory`, `make precommit` exits 2, the task reports `failed`, and the dispatcher re-runs it every ~5 minutes against the single job slot — observed on `bborbe/beactive` 2026-08-30 (4 identical failures in 18 minutes). Costs 48.7 MB (+3.2%, 49 packages); `tesseract-ocr-dev`/`leptonica-dev` deliberately excluded as `gosseract` never enters the compiled path

## v0.17.2

- change: remove the tag-triggered build workflow entirely — no CI build on tag push at all. Building + uploading the agent image is a purely local, deliberate action via `make buca` (VERSION=<tag>), tracked by the "Build and publish github-update-go-agent image on release" task (assignee bborbe), until a docker-build-agent takes over (decision 2026-08-27; supersedes v0.17.1's build-only validation)

## v0.17.1

- change: tag-push CI no longer auto-publishes the agent image to Docker Hub — it validates the tag builds (version-true, catches a broken release before publish) and publishing is a deliberate manual action (`make buca` per the "Build and publish github-update-go-agent image on release" task) until a docker-build-agent takes over (decision 2026-08-27)

## v0.17.0

- feat: agent startup logs the embedded `BUILD_GIT_VERSION` (`github-update-go-agent started phase=… version=…`) on every run — the job log now stamps which agent version executed, so `kubectl logs <job-pod> | grep -i version` shows the pinned tag (SC3 of the version-skew guard)

## v0.16.0

- feat: gate planning on the target repo's `.maintainer.yaml` `goUpdate.autoUpdate` consent flag — a repo that has not opted in (flag absent, false, or `.maintainer.yaml` missing) is skipped with a named `auto_update_disabled` reason and no update work; a transport fetch failure is non-fatal and surfaces as a `ConfigFetchWarning` on the `## Plan` block (distinguishable from a deliberate `false`), while malformed YAML / non-boolean value fails closed to `human_review` with `error_category=invalid_config`. Mirrors `github-releaser-agent`'s spec-059 gate; runs before clone so a skipped repo costs one contents-API round trip.

## v0.15.0

- feat: opt into `autoMerge.trivial` — mechanically trivial update PRs (go.mod / Dockerfile / CHANGELOG / workflow bumps) get the auto-merge label from github-pr-watcher, so GitHub-native auto-merge lands them once checks + review are green

## v0.14.0

- feat: ai_review on an already-merged PR routes `done` instead of `human_review` — when the update PR has shipped (MERGED state), the task auto-completes with no `## Your Move` block and no manual close, closing the merge-detection tail on the agent side

## v0.13.1

- fix: the execution step's forbidden-workflow-path guard now classifies `.github/workflows/*` changes instead of unconditionally refusing — a maintainer dep-bump's deterministic regeneration (content differs from origin/master base) is committed, a byte-identical no-op regeneration is skipped, and a brand-new workflow file (no base version) still refuses. The model is architecturally forbidden from editing workflows (no git/gh tools, prompt prohibition, App lacks Workflows permission — design D3), so a workflow change at commit time can only be the update's own regeneration.

## v0.13.0

- feat: publish agent image to Docker Hub on tag push — builds at the exact tag so the embedded version always matches (version-true by construction), closing the recurring "released tag has no image" gap

## v0.12.10

- chore: update github.com/bborbe/agent to v0.83.1, github.com/bborbe/errors to v1.5.21, github.com/bborbe/log to v1.6.25, github.com/bborbe/maintainer to v0.50.3

## v0.12.9

- chore: update github.com/bborbe/agent to v0.83.0, github.com/bborbe/cqrs to v0.6.8, github.com/bborbe/errors to v1.5.20, github.com/bborbe/kafka to v1.25.9, github.com/bborbe/log to v1.6.24, github.com/bborbe/maintainer to v0.50.2, github.com/bborbe/sentry to v1.9.27, github.com/bborbe/service to v1.10.9, github.com/bborbe/time to v1.27.10, github.com/bborbe/vault-cli to v0.116.2, github.com/onsi/ginkgo/v2 to v2.32.1, github.com/prometheus/client_golang to v1.24.1

## v0.12.8

- chore: update Go to 1.27.0

## v0.12.7

- fix: planning's plan-validation is now suppression-synced — `filterSuppressedVulns` drops operator-approved no-fix IDs from the plan's vulns before `validatePlanAgainstTable`, mirroring the scanner-table filter from v0.12.6. The model can still echo a suppressed ID (it appears in the task body's prior `## Failure` text even though it is absent from the filtered scanner table); validating such a plan against the filtered table hard-failed with `plan validation: vuln id ... not found in captured scanner output` (observed 2026-08-24 on hue), replacing the fixed re-park with a new failure.

## v0.12.6

- fix: planning's scanner table is now suppression-aware — `loadSuppressedVulnIDs` reads the repo's three fleet-convention suppression surfaces (`.osv-scanner.toml` `[[IgnoredVulns]]`, `.trivyignore`, `VULNCHECK_IGNORE` in Makefile/Makefile.precommit, including `\` continuation lines) and `FilterSuppressed` drops those IDs before the model sees them. Previously the gate targets' echoed output (Makefile source, osv-scanner ignored-vuln listings) leaked operator-approved no-fix IDs into the captured table, so planning re-parked a task on a suppression the operator already approved even though the gate passed (observed 2026-08-24 on hue: all 8 suppressed IDs re-flagged at planning after the SC6 suppressions landed).

## v0.12.5

- fix: the ai_review step's no_new_tag check compares remote tags against only the update branch's own commits (git rev-list origin/master..HEAD) instead of the whole history reachable from the pinned filing ref — a legitimate release tag already on master is no longer misreported as a tag leaked from the update pipeline, while a tag on a branch-introduced commit still rejects the review
- fix: the ai_review step accepts an already-MERGED update PR as the shipped success state instead of rejecting it with "pr state is MERGED, expected OPEN" — a merged task routes to human_review for the operator to close rather than publishing status=failed and re-filing the task forever

## v0.12.4

- feat: the planning and execution phases resolve the task's clone ref to the repo's current default-branch HEAD at run start instead of the stale filing SHA — the go-version bump and its precommit gate always run against the repo's current tooling, the pinned SHA stays recorded for provenance and still names the deterministic work branch, and a current-HEAD resolution failure stops the run loudly rather than falling back to the stale base
- docs: update `docs/design.md` clone-at-ref semantics to the run-start-resolution behavior — § 3.3 annotates the frontmatter `ref` as filing-time provenance/dedupe only, § 4.3 planning/execution record resolve-at-run-start side effects and the resolution-failure escalation, and § 4.4 clarifies the `Result.branch` invariant uses the pinned filing SHA rather than the resolved HEAD
- fix: spec-filing dedup `branchExistsOnOrigin` no longer reads a checkout-stage "pathspec ... did not match any file(s)" error as "branch exists". `CloneAtRef` is a full clone + checkout, so a missing `build-fixer/<sha>` branch surfaces at checkout, not as the clone-stage "Remote branch ... not found" — the old classifier fell through to assume-exists and skipped the push, producing `already_filed` with no branch actually on origin. Found by the dev e2e (v0.12.3 ran planning → `file_spec` from real gh logs, then dedup-skipped the push). Regression test added.

## v0.12.3

- fix: build-fix planning prefers `gh run view --log-failed` over the task body's Failing Workflows table — the table carries run URLs + job names (metadata), not the error text, so the diagnosis escalated `needs_input` on real failures it had no log access to. The gh fetch now runs first when gh is available; a body that already carries a real `## Error` / `## Log` snippet still short-circuits it.
- fix: `extractFailingWorkflowLogEvidence` also matches the watcher's `## Error` log-section heading (the github-build watcher emits the log snippet under `## Error`, not `## Log`), so `include_logs`-enabled task bodies actually reach the diagnosis.

## v0.12.2

- exclude no-fix docker/containerd advisories in checker config (GO-2026-4883/4887/5064/5338/5622/5932 v1 no-fix)
## v0.12.1

- fix: ship the common-problems knowledge base in the runtime image — `docs/common-problems.md` lived at a path only the build stage copied (`COPY . /workspace`), so `/workspace/docs/common-problems.md` did not exist in the deployed pod and the guardrail reference was dead. Moved to `agent/docs/common-problems.md` (carried by `COPY agent/ /agent/`) and the guardrail now reads `/agent/docs/common-problems.md`. Found by live e2e: the v0.11.0 self-update job parked a no-fix-advisory task (`needs_input`) because the model never saw the KB.
- fix: align the KB's no-fix-advisory entry with the design-D4 parking gate — the planning step deterministically parks `action: "park"` findings for the operator (suppression is operator-gated by design), so the KB now instructs the model to classify accurately and name the suppression surfaces, not to auto-exclude. Autonomous exclusion of a no-fix advisory would bypass the operator's required review.

## v0.12.0

- feat: build-fix agent as a second domain task type (`task_type: build-fix`) in the `github-update-go-agent` binary, dispatched via the framework's `map[TaskType]*Agent` table. The fixer consumes build-failure tasks and resolves one of four verdicts in planning: build already green → `no_fix_needed` (close); stale dep/vuln → chain a `github-update-go` task via Kafka CreateCommand; code/test bug → file a `kind: bug` spec on `build-fixer/<sha-short>` (dedup via branch existence); ambiguous → escalate. Execution is pure Go (no LLM) — the spec is built deterministically from the diagnosis. No separate repo/deployment: shares the binary's core plumbing.
- fix: bot-review round 2 — mark the fix-step `ghToken` fields `display:"length"` (secret-field convention) and move the nil-producer guard inside `CreateBuildFixChainEmitter`'s returned closure so the factory body stays pure composition.
- fix: bot-review round 3 — add `display:"length"` to the `osExecGhCli.ghToken` field and add `ctx.Done()` checks in the two `BuildEnv` merge loops (`buildClaudeEnv` now takes ctx; `cmd/run-task` Run loop returns `ctx.Err()` on cancellation).
- fix: bot-review round 4 — add `display:"length"` to `AnthropicAuthToken` (main.go + cmd/run-task) and `PEMKeyFile`, and thread `ctx` through the fix-planning helpers (`readFixRequired`, `extractFailingWorkflowLogEvidence`, `parseFixPlan`, `writeSpecFile`) adding `ctx.Done()` cancellation checks in their loops.
- fix: bot-review round 5 — replace the unrecognized `display:"password"` tag with `display:"length"` on `AnthropicAuthToken` (the argument library only knows `hidden`/`length`, so `password` fell through and printed the token verbatim), remove the duplicate nil-producer guard from `CreateBuildFixChainEmitter` (the caller owns the nil decision), and add boundary logs to `FetchFailedLogs`' `gh run list`/`run view` calls.
- fix: bot-review round 6 — propagate ctx cancellation from `readFixRequired` (returns `ctx.Err()` instead of silently empty values), extract the chained-task assembly into `buildChainCommand` so `CreateBuildFixChainEmitter`'s closure stays pure composition (no conditional), and add boundary logs to `gh pr list` / `gh pr view`.
- fix: bot-review round 7 — move the clone-url conditional into `chainFrontmatter` so `buildChainCommand` is conditional-free, and return an empty (not nil) env map from `buildClaudeEnv` on ctx cancellation.
- fix: bot-review round 8 — extract the chain-producer close into a named `closeChainProducer` helper so the `CreateBuildFixChainEmitter` closure contains no conditional.

## v0.11.0

- feat: baked-in common-problems knowledge base — `docs/common-problems.md` encodes the recurring Go-update failure classes (golangci-lint/Go mismatch → `GOLANGCI_LINT_VERSION` bump; no-fix advisory → per-repo exclusion, never fixable ones; stale pinned task ref → re-checkout origin head; DeadlineExceeded → fail fast) with symptom → confirm → fix → do-not structure. `agent/.claude/CLAUDE.md` now instructs the agent to read it at planning and execution and apply fixes autonomously instead of parking for the operator.

## v0.10.2

- fix: trivy scanner-table parser reads the Installed version as the Fixed version. trivy's table output gained a Status cell between Severity and Installed Version, shifting the Fixed Version cell one position right; the parser still assumed the legacy six-column offset, so a finding was planned with `fixed_version` = its currently-installed version and the model's targeted `go get <pkg>@<installed>` was a no-op — the gate stayed red and CI failed on otherwise-approved PRs (golang.org/x/mod v0.37.0 → v0.40.0, GO-2026-6179/6180, CVE-2026-56864/56865). The parser now detects the Status cell and reads the correct cell in both layouts.

## v0.10.1

- fix: deterministic CHANGELOG hygiene in the execution step — Go now guarantees the CHANGELOG is bot-review-clean before commit: canonical preamble on fresh files (kills the `preamble-frozen` critical), `## Unreleased` after the preamble on existing files, and a `chore:` bullet naming the actual go.mod bumps (kills `conventional-prefix-required` and the silent no-release on bullet-less bumps). The model's bullet is best-effort and superseded by this step.

## v0.10.0

- feat: CI-pin preflight in planning — the agent detects a hardcoded `go-version:` in `.github/workflows/*.yml` and escalates to human review with a precise manual fix (replace with `go-version-file: go.mod`) instead of opening a PR doomed to fail CI. Matrix pins (deliberate multi-version testing) are correctly not flagged. Pure-Go detection, no LLM cost; the agent remains architecturally forbidden from editing workflows.

## v0.9.8

- fix: check `ctx.Done()` before each gate target in the gate re-run loop. Each target is a `make` subprocess that can run for minutes, so a cancelled context previously still walked the whole target list — which matters more now that the Job's remaining budget is what the salvage path spends.
- fix: salvage completed work when the Claude sub-call fails after the update already succeeded. The gate targets are the deterministic verdict and the model's self-report never was, so a failed sub-call now re-runs the gates instead of discarding the workdir: green gates commit, push, and open a pull request; red gates fail with the Claude error as the recorded cause. The salvaged pull request is forced to **draft** even on a `PR_TARGET=ready` deployment — green gates prove the code compiles and tests pass, but not that the model finished its non-gated duties (notably the CHANGELOG bullet, whose absence on an `autoRelease` repo means the change merges but never ships), so salvaged work always gets human review.
- fix: bound the execution Claude sub-call with a 15-minute timeout (`claudeExecutionTimeout`, mirroring the existing `bulkUpdateTimeout`). Previously the sub-call was bounded only by the Job's 1800s `activeDeadlineSeconds`, which the Go step does not survive — the deadline kills the pod, so the gate re-run, commit, and push after the call never execute and an already-green update is discarded. The timeout returns control to Go while Job budget remains.
- fix: classify Claude sub-call failures instead of hardcoding `error_category: unknown`, and add `permission_denied` to the (documented closed) `ErrorCategory` enum. Recording a refused tool call as `unknown` is what made the 2026-08-16 incident read as a deadline problem rather than an allowlist one.
- fix: allow read-only shell text utilities (`grep`, `head`, `tail`, `cat`, `wc`, `sort`, `uniq`) in both the planning and execution Claude tool scopes, and add a "Tool discipline" section to the execution prompt steering the model to the `Grep`/`Read` tools and telling it to treat a Bash refusal as final rather than retrying it. The execution allowlist omitted `grep` while the repair playbook itself instructed `go mod graph | grep <pkg>` — so the prompt told the model to run a command the allowlist denied. A denied Bash call was not a cheap failure: the model retried until the Job's 1800s `activeDeadlineSeconds` expired, discarding an update that had already reached `gate_exit: 0` (observed 2026-08-16 on `bborbe/ip`, where the work branch was never pushed and no PR was opened despite a green run). Every stage of a shell pipeline is permitted independently, so allowing `grep` alone would still have failed the observed `grep ... | head -20` command.

## v0.9.7

- chore: bump the image toolchain to Go 1.27.0 (Dockerfile `golang:` base) and golangci-lint to v2.12.2 (the pinned v2.11.4 cannot parse Go 1.27's export-data format — "export data version 4 is greater than maximum supported version 2" — once the toolchain is bumped). Planning's bump target is the toolchain baked into the image (design D5), so while the image carried `1.26.6`, every `update_scope: golang` task would have bumped repos from 1.26.6 → 1.26.6 — a no-op on the very thing the task exists to do. The frontmatter `latest_go: 1.26.7` on the emitted tasks was stale on top of that (go.dev announced 1.27.0 on 2026-08-19). Nothing checks that the image's Go is current when building — the image build passed `check-version-tag` (tag matches tree) while the toolchain inside lagged two releases. The repo's own go.mod directive stays at 1.26.6: golangci-lint v2.11.4 cannot yet parse Go 1.27's export-data format, and the directive is irrelevant to the sweep (target = runtime.Version() of the built binary, not the directive). This bump makes the 91 in-flight golang tasks target 1.27.0 once the image exists on docker.io; the deploy waits for the official `golang:1.27.0` image publish.

## v0.9.6

- fix: execution's `validatePlan` readiness check mirrors planning's scope-aware `hasWorkForScope` instead of trusting the model's `outcome`/`has_work` labels. v0.9.3 fixed PLANNING to route a `no_update_needed` + `has_work: false` plan to execution when the plan's own fields showed in-scope work — but execution's guard re-read `plan.HasWork` and rejected the same plan it had just been routed to. On 2026-08-19 `bborbe/log` (`update_scope: deps`) carried `outcome: no_update_needed` + `has_work: false` while `dep_updates_expected: true`; v0.9.3 sent it to execution, and this guard failed it again. Same root class as the planning `||`: a model verdict trusted where a computed field belongs. The plan in markdown is already scope-filtered by planning's `appliesScope`, so `hasWorkForScope` on it is consistent with the decision that routed there. Counterfactual-verified: old label check fails exactly the regression spec, fix passes.

## v0.9.5

- fix: a missing `AUTO_MERGE_LABEL` no longer costs the pull request. `gh pr create --label <name>` fails outright when the label does not exist in the repo, so with `AUTO_MERGE_LABEL: auto-merge` configured fleet-wide and no repo actually defining that label, every run died at PR creation with `could not add label: 'auto-merge' not found` — the 2026-08-19 deps sweep stopped producing PRs entirely while planning and execution both succeeded. `CreatePR` now retries once without the label, logs at V(0) naming the label so the operator can create it, and opens the PR anyway: losing the auto-merge opt-in beats losing the PR. Safe against duplicates because gh validates labels before creating anything — verified on `bborbe/backup`, which had no PR at all after the failure.

## v0.9.4

- fix: keep `npm` in the runtime image instead of `apk del`-ing it after it installs the Claude CLI. Node survived that delete, npm did not, so any repo whose `make precommit` recurses into a JS subproject died at the planning gate with `npm: No such file or directory` (exit 127) — a task that can never pass and therefore retries forever. Observed on `bborbe/backup` during the 2026-08 deps sweep: 4+ consecutive jobs, ~8 min each, identical failure, burning the serial slot at `maxConcurrentJobs: 1`. Costs 7.5 MB (`npm-11.11.0-r0`); node was already present for the Claude CLI. Audited the rest of that RUN block against the deployed v0.9.2 image — npm was the only binary installed-then-deleted; curl, bash, git, gh, make, jq, column, node, gcc, go, trivy and claude all resolve.
- docs: list `AUTO_MERGE_LABEL` in design.md § 5.1 Inputs and § 5.2 Outputs — it was documented in the README env table but missing from the design doc's input/output contract

## v0.9.3

- fix: planning's close decision is driven by the plan's structured fields, never by the model's `outcome` label alone. The label sat in front of the scope check as an `||`, so it could only ever widen the close — `hasWorkForScope` was able to remove work but never to rescue it. On 2026-08-19 `bborbe/argument` (`update_scope: deps`) came back `no_update_needed` + `has_work: false` while the SAME plan object carried `dep_updates_expected: true`, and its reason had the scope inverted ("dep updates are out of scope since update_scope is deps"). The task completed with no PR and, being completed, never retried — while the repo really had three direct dep updates waiting (`bborbe/errors`, `bborbe/time`, `onsi/ginkgo/v2`). The contradiction now logs at V(0) with repo, scope and the model's own reason. Being wrong in this direction is bounded: if the fields overstate the work, execution's no-effective-change guard writes `no_update_needed` and routes to done — a wasted pass beats a silent skip. The deps-scope prompt section now also states explicitly that dep updates are in scope and that `dep_updates_expected: true` forces `has_work: true`, but the code no longer depends on the model reading it correctly.

## v0.9.2

- fix: `make build` refuses to stamp a version onto a tree that is not that version's tag (`check-version-tag`, escape hatch `ALLOW_UNTAGGED_BUILD=1`). The image publish is operator-run and `VERSION` defaults to the newest tag, so a build started before the tag lands — or with an explicit `VERSION=` for a tag that does not exist yet — silently stamps new-version metadata onto old code. This drifted twice in one day (2026-08-19): the `v0.9.0` image was built from a stale tree, and the `v0.9.1` image was pushed at 09:25Z from a binary built 09:20Z, while the `v0.9.1` tag was only cut at 09:39Z — so the published `v0.9.1` image did not contain the prompt fix that `v0.9.1` exists to ship. Nothing surfaced it: the tag, the changelog and the image name all agreed, and only grepping the image binary showed the fix absent.

## v0.9.1

- fix: the execution prompt's CHANGELOG step now (a) marks the bullet MANDATORY when the repo has a CHANGELOG.md, and (b) ties its wording to the update scope. Two real defects on the 2026-08-18 deps sweep: `bborbe/badgerkv` merged a dep bump with no `## Unreleased` entry, so the `autoRelease` releaser never cut a version and consumers never saw it; and `bborbe/kafka-topic-purger` shipped `update Go to 1.26.6 and update dependencies` on a diff containing zero go-directive changes — a false claim in a released changelog. The step now spells out the per-scope wording (`golang` / `deps` / `both`) and forbids mentioning the Go version on a deps-scope run.

## v0.9.0

- feat: apply an optional `AUTO_MERGE_LABEL` to every PR at creation (`gh pr create --label <value>`) so a deployment can opt its agent PRs into GitHub-native auto-merge. Empty (default) behaves exactly as before. Never-merge boundary held: the agent only labels, it never calls `gh pr merge`.

## v0.8.0

- feat: ai_review writes a ## Your Move operator-action block at the top of a human_review-routed task body — a clickable PR link, the merge action, and a plain-text change summary (Go version bump and/or dependency/vulnerability updates) — so the operator can act without reading the ## Plan / ## Result / ## Review JSON

## v0.7.0

- feat: add `update_scope` knob (`golang` | `deps` | `both`, default `both`). The per-task frontmatter `update_scope` (or the `UPDATE_SCOPE` env deployment default) selects what the update sequence touches: golang-only skips the bulk dep update and filters dep work out of `has_work`; deps-only skips the go-directive bump. Unset behaves exactly as the previous release.

## v0.6.0

- chore: bump `github.com/bborbe/agent` v0.79.0 -> v0.81.3 — carries the retry-vs-escalate fix: `failed` results preserve `assignee` so `trigger_count`/`max_triggers` retries fire, and escalation (assignee cleared + `previous_assignee`) happens only at cap exhaustion (spec 010/021/027).
## v0.5.1

- fix: planning captures and parses the repo's own gate scanner output in Go, validates every plan advisory ID verbatim against the captured table, and carries the verbatim scanner row on park escalations
- fix: planning refutes false workdir/sandbox/permission needs_input claims with a Go stat before they can clear the assignee, and logs planning sub-call tool_result bodies (token-redacted) at the deployed log level

## v0.5.0

- fix: run the bulk dependency update (`go get -u ./...` + `go mod tidy`) deterministically in Go before the execution model call, instead of instructing the model to run it. Left to the model, a long `go get` invited backgrounding: on 2026-08-16 an execution run put it in a harness background task, blocked on `TaskOutput` for 600s, timed out, and re-issued the **identical blocking call on the same `task_id`** — three rounds consumed the Job's whole 1800s `activeDeadlineSeconds` and it was killed having produced nothing (`bborbe/ip` job `bc3c6599`; also `bborbe/run`, `bborbe/beactive`). Raising the deadline cannot fix it — waiting again is the bug. Each command now runs under a hard 8-minute timeout with no retry. Same reasoning that moved the ast-grep funnel into Go in `github-pr-review-agent`: when a model can express a step in many forms, remove the step from the model rather than constraining the forms.
- fix: the anti-backgrounding rule in both prompts named only the shell forms (`&`, `nohup`, detached jobs), so the harness's own `run_in_background` / `TaskOutput` read as permitted — the very forms that caused the outages. Both are now named explicitly, with the failure described so the rule is not mistaken for boilerplate.
- fix: the bulk-update loop checks `ctx.Done()` between commands, and each subprocess is logged on start as well as on completion. The start line is the point: this step exists because a long `go get` once hung invisibly, and a run that never returns must be distinguishable from one that was never attempted. Elapsed time is left to glog's per-line timestamps rather than a `time.Now()` read, keeping the package free of direct clock access.
- feat: `BulkUpdateResult` is fail-closed — a tooling failure comes back as `Ran=false` plus a reason, which the prompt surfaces as **"Bulk update — DID NOT RUN"** with instructions to run it in the foreground. The model is never left to assume the dependency graph was updated.

## v0.4.1

- fix: bump the Dockerfile build stage from `golang:1.26.5` to `golang:1.26.6` — v0.3.1 raised the `go.mod` directive to `1.26.6` but left the base image behind, so every image build since has failed at `go build` with `go.mod requires go >= 1.26.6 (running go 1.26.5; GOTOOLCHAIN=local)`. Nothing surfaced it because the image publish is a manual step: v0.3.1 and v0.4.0 both cut git tags with no corresponding Docker image, and the breakage only appeared at mirror time as `docker.io/bborbe/github-update-go-agent:v0.4.0: not found`

## v0.4.0

- feat: add PR_TARGET setting (draft | ready, default draft) selecting whether the agent opens draft or ready-for-review pull requests; GhCli.CreateDraftPR renamed to CreatePR and parameterized on the target
- feat: add PRTarget value type (draft | ready) with ParsePRTarget defaulting to draft when unset
- feat: ai_review compares the pull request's observed draft-ness against the configured PR_TARGET instead of requiring draft unconditionally; a mismatch declines with a note naming both the observed and the configured state, while checks.pr_draft keeps reporting raw observed draft-ness
- chore: gitignore dark-factory runtime artifacts (`.dark-factory.lock`, `.dark-factory.log`, `prompts/log/`, `specs/log/`) and untrack the ones a daemon run had swept into a commit — matches the convention in the dark-factory repo itself, which tracks only `prompts/completed/` and `specs/`
- docs: README, design doc and review-output comments now describe the configurable PR_TARGET (draft default | ready) instead of asserting the agent only ever opens drafts; the design doc's §7.0 capability-removal record carries a dated reversal note, and the merge and flip prohibitions are restated explicitly

## v0.3.1

- fix: bump `golang.org/x/mod` from `v0.37.0` to `v0.40.0` — clears GO-2026-6179 (transparency-log tile verification bypass in `sumdb/tlog`) and GO-2026-6180 (unrelated unauthenticated hashes accepted in `sumdb` Lookup), both flagged by `make vulncheck`
- chore: bump go directive from `1.26.5` to `1.26.6` — clears 4 stdlib advisories flagged by `osv-scanner` (GO-2026-5026, GO-2026-5972, GO-2026-6090, GO-2026-6218), all fixed in 1.26.6. `make precommit` was red on master before this change

## v0.3.0

- feat: installation-scope allowlist preflight (F9) — planning now checks the repo against the GitHub App installation's repository list (`gh api /installation/repositories`) before cloning and parks NeedsInput naming the allowlist when the repo is outside it; previously an out-of-scope task (dev App is repo-scoped by design) burned a full update run and only failed at `git push` (dev runs on bborbe/lock and bborbe/argument, 2026-07-21); unknown verdicts (local GH_TOKEN PAT fallback, API errors) never deny — the check fails open and push remains the enforcement backstop

## v0.2.4

- fix: add `gcc` + `musl-dev` to the runtime image so repo gates can run `go test -race` (requires cgo) — dev run #4 (`bborbe/lock`) parked with `go: -race requires cgo; enable cgo by setting CGO_ENABLED=1` because the alpine runtime stage had no C toolchain; verified `go test -race` passes on alpine/musl with these two packages

## v0.2.3

- fix: prose-tolerant LLM JSON extraction — `parseJSONResponse` now tries three strategies (raw JSON, fenced ` ```json ` block, LAST balanced `{...}` block in the text) instead of feeding the whole response straight to `json.Unmarshal`; fixes dev run #2 where the planning Claude/MiniMax sub-call ended its final message with a prose paragraph followed by the correct JSON object on its own line, and failed with `parse planning output: unmarshal llm json response: invalid character 'T' looking for beginning of value` even after prompt hardening ("final message must be exactly JSON") — prompt hardening reduces but cannot eliminate this LLM behavior, so the parser now tolerates it; ported the 3-strategy approach from `github-releaser-agent` `pkg/prompts.ParseBumpVerdict`; extracted into shared `pkg/llmjson.go` used by both planning (`PlanOutput`) and execution (`executionReport`) sub-call parsing

## v0.2.2

- fix: execution step no-effective-change guard — when the changed-files set after the Claude update sub-call is empty or contains only `CHANGELOG.md`, write `## Result` outcome=`no_update_needed` and route to `done` instead of committing/pushing/opening a draft PR; fixes the go-skeleton PR #51 incident where planning classified `has_work: true` off stale INDIRECT deps but `go get -u ./...` + `go mod tidy` no-oped under MVS, leaving only a fabricated CHANGELOG bullet
- chore: bump `github.com/bborbe/agent` to v0.72.0 → v0.79.0 (deliverer: `Status:Done` + empty `NextPhase` is now an in-place save, not task completion — prevents transient premature task completion from preflight publishes) — audited all `AgentStatusDone` returns; every phase-terminal path (planning `no_update_needed`/`ready`, execution success x3 incl. the new no-effective-change guard, review approved) already emits an explicit `NextPhase`, so no behavior change was required

## v0.2.1

- fix: harden planning/execution prompts with an explicit command-discipline block — run gate commands (`make check`/`make precommit`) to completion in the foreground, never background them or end the turn with "waiting for the background run"; final message must be exactly the required JSON, no prose before/after
- docs: document local-run gotchas (`-claude-config-dir=$HOME/.claude-agent`, unsetting session `ANTHROPIC_BASE_URL`/`ANTHROPIC_MODEL`/`ANTHROPIC_AUTH_TOKEN`) in README.md and cmd/run-task/README.md

## v0.2.0

- feat: implement planning phase — clone at ref, Claude gate-target/vuln classification, typed `## Plan`, park on unfixable findings naming the three suppression surfaces (design D4)
- feat: implement execution phase — custom Go step embedding a git/gh-less Claude update+repair sub-call, deterministic gate re-run, workflow-edit guard, bot-identity commit, `--no-follow-tags` push, `gh pr create --draft`, typed `## Result` with replay/PR-adopt idempotency guards
- feat: implement ai_review phase — pure-Go verifier (PR open+draft, fresh-worktree gate re-run, CHANGELOG `## Unreleased` + no new version header, no tag at branch commits), typed `## Review`, human_review routing on success only
- feat: add GitOps/GhCli/GateRunner seams, GitHub App IAT auth (APP_ID/INSTALLATION_ID/PEM) with raw GH_TOKEN fallback, claude-auth + gh-token preflights
- feat: replace template prompts with planning/execution phase prompts embedding the execution repair playbook
- feat: extend runtime image with Go toolchain, git, gh, make, jq, column, and trivy for in-pod repo gates

## v0.1.0

- feat: scaffold github-update-go-agent from bborbe/agent-claude template — module rename, design doc (docs/design.md)
