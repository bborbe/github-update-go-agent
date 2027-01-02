---
status: draft
page_type: knowledge
tags:
  - knowledge-base
  - agent
  - design
date: 2026-07-21
---
Tags: [[GitHub Update Go Agent]] [[Agent Design Guide]] [[GitHub Update Go Agent - Base]] [[Go Agent Implementation Guide]] [[Agent Task File Contract]]

---

Filled-in [[Agent Design Guide]] design doc for `github-update-go-agent` (Stage-2 MVP, goal [[GitHub Update Go Agent - Base]]). **Vault staging copy** — moves to `github-update-go-agent/docs/design.md` at scaffold time; this page then becomes a stub pointer (repo-resident design pattern, per [[Agent Hub]]).

## Key decisions (with rejected alternatives)

| # | Decision | Alternative rejected | Why |
|---|---|---|---|
| D1 | **Claude-based mixed shape** (rev. 2026-07-21 operator review): `agent-claude` template as base; Claude planning + Claude execution steps (distinct prompts + per-phase tool scopes, pr-reviewer style); **pure-Go ai_review** | Pure-Go throughout (agent/code shape) — first draft | Pure-Go parks on exactly the high-value cases: dep bumps that break APIs/tests, vuln fixes needing code edits. LLM execution repairs to green — the prototype's observed strength (fleet: 35/44 auto-fixed). ai_review stays deterministic Go: checks are mechanical and a fresh non-LLM verifier cannot rubber-stamp |
| D2 | **No Python `updater` in the image** — the execution prompt embeds `updater`'s validated `--no-git` step sequence (version bump → excludes → `go get -u`+tidy → targeted `go get @fixed` → OSV fix → indirect cleanup → build + targeted tests) as instructions Claude executes with native go commands, repairing breakage as needed; the gate targets run in the Go step, with one bounded Claude repair call if one is red | Bundle Python `updater` (needs Python 3.14 + uv + `ANTHROPIC_API_KEY`) in the image | Lean image; the sequence is the validated subset; `updater`'s git-mode features (changelog finalize, tag) are *banned* here anyway; Claude executing the sequence directly can also fix what the mechanical tool cannot |
| D3 | **GitHub App pair per stage, least-privilege**: Contents R/W + Pull requests R/W + Metadata R, **no Workflows** | Reuse an existing App / user PAT | Capability removal beats prose (§7.0): agent physically cannot touch `.github/workflows/`; PR write needed because this agent *creates* draft PRs (delta vs dark-factory-agent which only pushes) |
| D4 | **No-fix vuln → park whole task at planning** (`needs_input` naming the CVEs). A finding with a **populated** `fixed_version` is never parked — `reclassifyFixableParks` routes it to the bump path first, because that field names the version that clears it | Auto-suppress via `.trivyignore`/`.osv-scanner.toml`; or fix-the-fixable + open PR with red gate | Suppression is a human risk call (learning #7). Partial-fix PR impossible: un-suppressed finding keeps the gate red and no PR opens on red. Operator suppresses with justification, re-delegates; agent then sees a clean classification and proceeds. The agent never *adds* a suppression, but it does perform **stale-ignore removal** — deleting an ignore the OSV classifier proves dead, which is cleanup of a human decision that no longer applies, never a new risk call. A populated `fixed_version` on a parked finding is self-contradictory — it names the fix while calling it unfixable — and on 2026-11-12 misled a goal manager into proposing a fleet-wide suppression |
| D5 | **Target Go version = latest published patch for the minor line the repo runs** — the baseline is the `go` directive named by the workflow's `setup-go`/`go-version-file` step, and failing that the repo's own `go.mod` directive; the target is the highest stable patch for that minor line, read from the Go release index. The image toolchain is the target only when the repo carries neither. When the index is unreachable, non-200, or has no stable release for that line, the baseline is kept — never the image toolchain, and never a version below the baseline (a lower target would write a downgrade into the directive). A run that concludes `no_update_needed` while the image toolchain sits below a target the repo still needs is a **failure**, not a success: it ends `Failed`/`human_review` with a `target_unreachable` reason naming both versions | Trust the image toolchain (the superseded D5); trust watcher's `latest_go` frontmatter | The directive CI installs is the toolchain vulncheck runs against, so a newer pod toolchain hides stdlib findings CI will flag. Targeting the image toolchain made the agent report `no_update_needed` whenever `go.mod` already equalled the pod's Go, so a repo sitting behind a patch release never moved and its vulncheck stayed red — and because no PR was opened, the watcher's emission claim kept suppressing the repo until its TTL expired. Watcher's `latest_go` stays a trigger signal only |

## Suppression surfaces (fleet convention — validated on go-skeleton 2026-07-21)

Three scanners, three ignore surfaces; a single unfixable finding may need entries in **up to all three** (real example: `GO-2026-5932` openpgp appears in all three files in `bborbe/go-skeleton`):

| Scanner | Gate target | Ignore surface | Format |
|---|---|---|---|
| govulncheck | `make vulncheck` | `Makefile.precommit` → `VULNCHECK_IGNORE ?= <ids>` | space-separated `GO-*` IDs (Make variable) |
| osv-scanner | `make osv-scanner` | `.osv-scanner.toml` | `[[IgnoredVulns]]` with `id` + `reason` |
| trivy | `make trivy` | `.trivyignore` | one `CVE-*`/`GHSA-*`/`GO-*` per line, `# reason` comment |

MVP consequences (D4): the agent **reads** these (the gate already respects them) and **never adds** a suppression — on an unfixable finding, planning parks with a message naming the finding ID, the scanner(s) that flagged it, the exact file(s) an operator-approved suppression would touch, and a pointer to [[Exclude a No-Fix Vulnerability Across the Fleet]] (whose idempotent helper `add-vuln-ignore.sh` patches all three surfaces; note `VULNCHECK_IGNORE` may live in `Makefile` OR `Makefile.precommit`, and osv-scanner sometimes needs the `GHSA-*` alias as a second block). The one write the agent does make is **stale ignore removal**: the planning phase classifies every ignored ID against OSV and the execution phase deletes each entry proven **stale** (withdrawn, package absent from the module graph, or the in-use version outside every affected range) from all three surfaces in its PR. A merged CVE/GHSA alias is resolved through its `GO-*` record first, because OSV 404s on the alias and a recorded 404 is not evidence of legitimacy. Legitimate and unresolvable IDs are never removed. Stage-3 candidate: agent applies the suppression itself via the helper under operator pre-approval — not MVP.

## Execution repair playbook (embedded in `pkg/prompts/execution.md`)

Distilled from [[Go Vulnerable Indirect Dep - Bump Parent vs Pin]], [[Go Directive Pins CI Toolchain for Stdlib Vulncheck]], and `coding/docs/go-mod-dependency-fix-guide.md`:

1. **Tidy after every `go get`** (MUST) — `go get` leaves the MVS graph inconsistent; `go mod tidy` is the canonical reconcile. Verify with `make test`, never `go build ./...` alone.
2. **Vulnerable indirect dep → bump the parent, not a bare pin.** `go mod graph | grep <pkg>` → find parent → verify in a /tmp throwaway module that the newer parent drops the chain → bump parent. Bare `// indirect` pins are silently removed by the next tidy (MVS regresses to the vulnerable version — real incident: auth-http-proxy CVE-2026-46680 re-fired after `go mod tidy`).
3. **Double-tidy litmus** — after any vuln fix: `go mod tidy && ! grep -q '<vuln-pkg>' go.mod` run twice; if the second tidy reintroduces it, escalate to `replace`/`exclude` with a CVE-naming comment.
4. **Prefer `exclude` over cross-repo `replace`** for skipping a broken version (MVS picks the next valid one); `replace` only for redirect semantics.
5. **Stdlib CVEs are toolchain-relative** — CI pins to the `go.mod` directive (`go-version-file: go.mod`); a newer pod toolchain hides stdlib findings CI will flag. Therefore the directive bump to the latest patch for that minor line (D5) is mandatory in every PR, plus the Dockerfile `golang:` base — "found in <pkg>@go1.X.Y where X.Y = directive" is the tell.
6. **Broken transitive pre-release after `go get -u`** — try `go mod tidy` first, then bump the *direct* deps that pull it; forced downgrades cascade — don't fight MVS.

# 1. Motivation

## 1.1 Problem
The Stage-1 prototype removed per-repo manual work but the operator must still *invoke* `/github-update-go-task-agent` once per task — at fleet scale (2026-07-19 sweep: 44 tasks) the invocation loop is the new bottleneck, keeping the operator's laptop and attention in the hot path for hours.

## 1.2 Current manual alternative
Run a watcher command → for each emitted task run the agent slash command → shepherd. Steps 1–2 are mechanical; only review+merge needs a human.

## 1.3 Do-nothing cost
~2–5 min operator attention per task × fleet sweeps (~44 tasks/sweep, monthly-ish) + serialization on one laptop session; vuln fix latency tied to operator availability (same-day security response target at risk).

## 1.4 Success measures (1 month post-deploy)
Tasks emitted by any watcher command become draft PRs with **zero** agent invocations; parked tasks carry precise reasons; operator time per sweep drops to review+merge only (~1–2 min/PR, per [[Update or Fix GitHub Go Repositories]]).

# 2. Identity

- **2.1 Name:** `github-update-go` — assignee `github-update-go-agent`, image/repo `github-update-go-agent`, CRD `agent-github-update-go`. Assignee unique fleet-wide.
- **2.2 Purpose:** Consumes `github-update-go` tasks to land a reviewable draft PR that brings a Go repo to current toolchain + dependencies with zero open fixable vulnerabilities and a green repo gate.
- **2.3 Repo:** standalone `bborbe/github-update-go-agent`, cloned from the `agent-claude` template (post-monorepo-split convention; sibling of `github-dark-factory-agent`).
- **2.4 Pattern:** B (ephemeral Job) on `lib.NewAgent`, `bborbe/agent v0.72+`.
- **2.5 Runtime:** Claude Code CLI (planning + execution) + pure Go (ai_review, preflights, plumbing) — D1. Image = `agent-claude` Dockerfile shape (alpine + go toolchain + make/git/gh + scanners + nodejs/claude-code). ⚠️ "shape" means **copied structure, not inheritance**: this repo's `Dockerfile` is standalone and drifts from `agent-claude`'s. That drift is exactly how it kept missing `openssl` for five days after `agent-claude#38` added `openssl` to the *agent-claude* image (2026-10-14) — treat the two Dockerfiles as independent, never as one. The same drift class recurred for `shellcheck` (2026-11-15) — a binary a *target repo's* gate execs, so it belongs in this image's runtime stage, not the build stage. `CLAUDE_CONFIG_DIR` matches image `HOME` (`/home/claude/.claude`), OAuth via PVC per template. Release tags auto-build the image in-cluster (the prod `github-release-watcher` dispatches a BuildKit build Job on the release webhook, pushing Docker Hub and the internal registry); the local Docker daemon and the sun-cluster Job remain for scratch builds — see the README's [Build section](../README.md#build).
- **2.6 Task types:** `github-update-go` + `healthcheck` + `oauth-probe` (Claude OAuth present → probe it, per agent-claude template).

# 3. Integration

## 3.1 Trigger
Stage-2 primary: existing Stage-1 emit commands (`/github-update-go-repo-watcher`, `/github-update-go-vuln-watcher`, `/github-update-go-repo-trigger`) — operator-fired, emitting to `24 Tasks/`; controller → Kafka → executor → Job. Stage-3: `repo-update-watcher` Go service (non-goal here).

## 3.2 Task producer
The three slash commands; dedup via deterministic `task_identifier` from `(owner, repo, head_sha)` — Stage-1 SHA1-shaped, Stage-2 accepts both; new emissions may move to UUID5 via lib helper when the watcher graduates (contract-compatible: field stays deterministic).

## 3.3 Task format
Per [[Agent Task File Contract]] — 7 required fields plus domain fields (unchanged from Stage 1):

```yaml
task_type: github-update-go
assignee: github-update-go-agent
phase: planning
status: in_progress
stage: dev
task_identifier: <deterministic from (owner, repo, head_sha)>
title: Update Go <owner>/<repo> at <sha:7>
repo: <owner>/<repo>
clone_url: git@github.com:<owner>/<repo>.git   # agent rewrites to https for App-token auth
ref: <full HEAD SHA>   # filing SHA — provenance + dedupe only; the agent clones the current default-branch HEAD resolved at run start
current_go: <X.Y.Z>    # watcher signal only
latest_go: <X.Y.Z>     # watcher signal only (D5: agent targets the latest patch for the directive's minor line)
advisory:              # OPTIONAL — at most one externally-supplied advisory per task
  id: CVE-2026-12345   # GO-<year>-<n> | CVE-<year>-<n> | GHSA-<grp>-<grp>-<grp>
  package: golang.org/x/text
  fixed_version: v0.39.0
  source: osv-feed     # the row's scanner label becomes external:<source>
vulns:                 # OPTIONAL — the advisories this task exists to clear (written by github-vuln-watcher)
  - GO-<year>-<n>      # GO-<year>-<n> | CVE-<year>-<n> | GHSA-<grp>-<grp>-<grp>
  - CVE-<year>-<n>
vuln_count: 2          # watcher signal only; never read for a decision
```

`vulns` is the vuln-scope signal: a non-empty list selects vuln-scoped mode, where the deterministic `go get -u ./...` sweep is skipped and only the modules behind the listed advisories are bumped. Every element must match one of the accepted advisory-ID shapes (`GO-<year>-<n>`, `CVE-<year>-<n>`, `GHSA-xxxx-xxxx-xxxx`). A malformed list — a scalar instead of a list, a non-string element, or an element outside those shapes — ends planning with `needs_input` naming `vulns` and the offending value, before any gate target runs; execution fails closed with the same message. An absent or empty list means "not vuln-scoped" and the ordinary path runs unchanged. `vuln_count` is informational only and is never consulted. `advisory` outranks `vulns`: a task carrying both runs the advisory path.

Body = operator-readable header only; never a data source.

`advisory` is the frozen external-advisory contract: a single mapping whose four keys `id`, `package`, `fixed_version` and `source` are all required and non-empty; unrecognized extra keys are ignored. The accepted ID shapes are `GO-<year>-<n>`, `CVE-<year>-<n>` and `GHSA-xxxx-xxxx-xxxx`. A block that fails validation — an ID outside those shapes, an empty `package`, an unparseable `fixed_version`, a missing key, or a list instead of a mapping — ends planning with `needs_input` naming the offending field and its raw value, before any gate target runs; the same block failing to validate at review time fails the review closed instead. A second advisory written under a different key name is not the block and has no effect — file one task per advisory.

## 3.4 Upstream dependencies

| Dependency | Availability | Failure mode |
|---|---|---|
| GitHub API + git remote (App IAT) | hard | `failed` — controller parks |
| Kafka (result delivery) | hard when `TASK_ID` set | Job exit non-zero → redeliver |
| Target repo Makefile w/ gate target(s) | hard | `needs_input` "no gate target found" |
| Scanner binaries in image (trivy, osv-scanner, govulncheck) | hard (baked) | image-build-time failure, not runtime |

## 3.5 Downstream consumers
Human reviews + promotes the draft (runbook [[Update or Fix GitHub Go Repositories]] step 3) → `pr-review-agent` (step 4) → human merge (step 5) → `github-releaser-agent` versions + tags on merge (step 6).  When `PR_TARGET: ready` the pull request opens ready for review and reaches `pr-review-agent` without step 3.  Parked tasks surface via `assignee == ""` operator inbox.

# 4. Behavior

## 4.1 Supported statuses
`[in_progress]` (default).

## 4.2 Supported phases

| Phase | Supported | Step impl | Purpose |
|---|---|---|---|
| `planning` | yes | preflights (claude-auth, gh-token — lift from dark-factory-agent) + `claude.NewAgentStep` w/ planning prompt | clone, detect gate targets, run scanners, classify findings (fix / park), write `## Plan` |
| `execution` | yes | preflight (claude-auth) + **custom Go step embedding Claude** (pr-reviewer CheckoutExecutionStep / releaser GitOps shape) | Go: clone+branch via `GitOps` seam → Claude (workdir-scoped, **no git/gh tools**): update sequence + build + targeted tests + CHANGELOG bullet → Go: run every gate target; a red target gets one bounded Claude repair sub-call, then every target is re-run → committed-files guard, commit (bot identity via `-c`), push `--no-follow-tags`, `gh pr create` (`--draft` only when the target is draft), `## Result` |
| `ai_review` | yes | custom pure-Go `VerifyStep` | independently verify PR + gate + scanners, write `## Review`, route `human_review` |

## 4.3 Per-phase decisions

**planning**
| Decision | Value |
|---|---|
| Input | frontmatter `repo`, `clone_url`, `ref`, `update_scope` (optional; default `both`), `advisory` (optional; one externally-supplied advisory block — keys `id`, `package`, `fixed_version`, `source`), `vulns` (optional; the advisory IDs this task exists to clear — a non-empty list selects vuln-scoped mode) — `ref` is provenance/branch-name only; clone base is the resolved default-branch HEAD |
| Output | `PlanOutput{go_bump{from,to}, dep_updates_expected bool, gate_targets []string, vulns []{id, package, fixed_version, action fix\|park, reason}, has_work bool}` → `## Plan` |
| Side effects | resolve the repo's current default-branch HEAD at run start; bare-clone + worktree @ resolved HEAD (read-only wrt origin); detect gate targets from Makefile (`precommit`, `check`, `vulncheck`); run the repo's own scanner targets; enumerate outdated deps |
| Allowed tools | `Read, Grep, Glob, Bash(git:*), Bash(go:*), Bash(make:*)` — no Edit/Write, no push |
| Model | Sonnet |
| Prompt module | `pkg/prompts/planning.md` — lifted from the slash command's planning section + learning #3 (repo's own multi-scanner gate, never hardcoded `govulncheck`) |
| Duration | < 5 min |
| Next on success | `execution` (has_work) · `done`+`status: completed` (`no_update_needed`) |
| Failure | any park-action vuln **after `reclassifyFixableParks`** → `needs_input` naming CVEs (D4; a finding with a populated `fixed_version` is reclassified to `fix` and never reaches the park path); nested/multi-module root → `needs_input`; gate target fails with no parseable findings → `needs_input` (broken gate parks, never auto-retried — spec 006); clone/auth fail → `failed`; current-HEAD resolution fail → `failed` naming the resolution step (no fallback to the stale pinned ref) |
| Preconditions | required frontmatter present; single Go module at repo root |
| Postconditions | `## Plan` JSON present; phase advanced |

**execution**
| Decision | Value |
|---|---|
| Input | frontmatter + `## Plan` (via `ExtractSection[PlanOutput]`) |
| Output | `ResultOutput{outcome, branch, pr_url, gate_exit int, deps_updated int, vulns_fixed []string}` → `## Result` |
| Side effects | worktree @ current default-branch HEAD (resolved at run start); `git switch -c fix/update-go-<ref:7>` (ref = pinned filing SHA — deterministic replay guard); **update sequence per D2** (go-directive bump targeting the latest patch for the directive's minor line (D5) → excludes/replaces → `go get -u ./...` + `go mod tidy` → targeted `go get <pkg>@<fixed>` per plan → OSV/indirect cleanup) — **except on an advisory-driven task or a vuln-scoped task** (frontmatter carries an `advisory` block or a non-empty `vulns` list), where the `go get -u ./...` sweep is deliberately skipped: it takes every module to @latest, a superset of the advisory's `fixed_version` (and of every listed vuln's `fixed_version`) whenever a newer release exists, which makes the targeted pin that follows a no-op or a downgrade and destroys the "this advisory is fixed" reading of the diff. On that path the targeted `go get <pkg>@<fixed_version>` is the whole bump → **build + targeted tests (bounded)**: Claude runs `go build ./...` and `go test` on the packages it edited, and may edit code to fix compile/test breakage *caused by the bumps* (never unrelated refactors); it never runs the plan's gate targets → changelog entry: on a from-commits target (`.maintainer.yaml` declares `changelog: from-commits` and CHANGELOG.md has no `## Unreleased` heading) the bump commit subject is a conventional `fix: update <module> to <version>` naming the bumped modules and CHANGELOG.md is not touched; on every other target the deterministic writer adds the `## Unreleased` bullet → Go runs ALL detected gate targets, and on a red target gives Claude exactly ONE bounded repair sub-call (`gate_repair.md`) before re-running every target — the second run is the verdict → commit (no attribution) → `git push --no-follow-tags -u origin <branch>` → `gh pr create` (`--draft` only when the target is draft) |
| Allowed tools (Claude sub-call only) | `Read, Grep, Glob, Edit, Write, Bash(go:*), Bash(make:*)` — **no git, no gh**: all git/PR side effects are the Go step's (releaser-lifted `GitOps` seam: `injectToken`/HTTPS-normalize/`RedactToken`, per-invocation `-c` bot identity, explicit `add -- <paths>`, committed-files guard incl. no-`.github/workflows`, push `--no-follow-tags`, `gh pr create` (`--draft` only when the target is draft)) |
| Model | Sonnet |
| Prompt module | `pkg/prompts/execution.md` — the slash command's execution section incl. the release-agent integration block (the Go step owns the changelog on both paths: conventional commit subject on a from-commits target, `## Unreleased` bullet otherwise; never tag) + repair-scope bounds; `pkg/prompts/gate_repair.md` — the bounded gate-repair sub-call (same scope limits, no suppression, one target confirmation at most) |
| Duration | 5–20 min (repo test suites) |
| Next on success | `ai_review` |
| Failure | gate red after the repair cycle (or after a repair skipped for insufficient Job budget) → `failed` with tail of failing output (resume cursor = execution); push/PR fail → `failed` |
| Preconditions | `## Plan` exists with `has_work: true` |
| Postconditions | PR open (draft by default; ready when `PR_TARGET: ready`); `## Result` present; no tag created anywhere |

**ai_review**
| Decision | Value |
|---|---|
| Input | `## Plan` + `## Result` |
| Output | `ReviewOutput{approved bool, checks{pr_open, pr_draft, gate_green, vulns_clear, changelog_unreleased, no_new_tag}, notes}` → `## Review` |
| Side effects | `gh pr view --json state,isDraft` (a MERGED PR is the shipped state — accepted, no "expected OPEN" rejection); fresh worktree @ branch; re-run gate targets; for a task whose frontmatter carries an `advisory` block, resolve the advisory's package in the branch's module graph and require its installed version to be at or above the advisory's `fixed_version` — an independent Go check that never reads `## Plan` or `## Result` and fails closed when the version is undeterminable; verify no new `## vX.Y.Z` header and, on a from-commits target, at least one conventional commit subject on the branch (the commit subject is the entry), else a CHANGELOG bullet under `## Unreleased`; `git ls-remote --tags` shows no tag at branch-introduced commits (a tag on a base-reachable release-history commit is not a leak) |
| Duration | 5–15 min |
| Next on success | `human_review` (the ONLY writer of that phase; success semantics per doctrine) |
| Failure | any check false → `## Review` with `approved: false` + `Status: failed` (controller parks; body keeps the verdict) |
| Preconditions | `## Plan` + `## Result` exist |
| Postconditions | `## Review` present; on approval the body additionally opens with the plain-text `## Your Move` operator-action block |

## 4.4 State passing + invariants
`## Plan` / `## Result` / `## Review` as typed JSON via `agentlib.MarshalSectionTyped` / `ExtractSection[T]` (never `strings.Index`). Invariants: `Result.branch == "fix/update-go-" + ref[:7]` (`ref` = the pinned frontmatter filing SHA, not the resolved HEAD); `Result.vulns_fixed ⊆ {v.id | v ∈ Plan.vulns, action=fix}`; `Review.checks.gate_green` derived from re-execution, not from `Result.gate_exit`. `Review.checks.no_new_tag` compares remote tags against git rev-list origin/master..HEAD — only branch-introduced commits count; a tag on a base-reachable release-history commit is not a leak. A MERGED PR is the shipped success state and is accepted (routes human_review so the operator closes the task); only non-shipped states (e.g. CLOSED) are rejected with "expected OPEN". A `human_review`-routed task (ai_review approval) additionally opens with a plain-text `## Your Move` operator-action block — PR link + merge action + change summary — written via `FindSection`/`InsertSection`, not `MarshalSectionTyped` (deliberate exception: the block carries no JSON).

## 4.5 Non-goals
Per goal: no watcher service, no auto-merge/ready, no auto-suppress, no NPM/Python, no major Go bumps (1.x→2.0 → `needs_input`), no trading monorepo, no full `updater` port, no capabilities beyond the prototype.

# 5. Data Contract

## 5.1 Inputs
Task frontmatter (Kafka `TASK_CONTENT`); target repo via git clone (App IAT over HTTPS); repo Makefile (gate detection); scanner outputs (parsed for finding id + fixed-version); `go list -u -m` output; `PR_TARGET` (`draft` default | `ready`) from Job environment, selecting the pull-request target at creation time; `UPDATE_SCOPE` (`both` default | `golang` | `deps`) from Job environment, selecting what the update sequence touches — frontmatter `update_scope` (same values) overrides the env default per task, allowing a watcher/trigger to scope a single sweep (e.g. golang-only backports); `advisory` (optional task-frontmatter block carrying one externally-supplied advisory — `id`, `package`, `fixed_version`, `source` — validated in Go and admitted into the planning findings table as a row labelled `external:<source>`, and independently re-verified at ai_review against the branch's module graph); `vulns` (optional task-frontmatter list of advisory IDs written by `github-vuln-watcher` — a non-empty list selects vuln-scoped mode, where the deterministic sweep is skipped and only the listed advisories' modules are bumped; `vuln_count` is informational and never read); `AUTO_MERGE_LABEL` (unset default) from Job environment, naming a label applied at PR creation so a deployment can opt its agent PRs into GitHub-native auto-merge — arming happens outside this agent (see § 7.0); `HUMAN_REVIEW_OWNER` (unset default) from Job environment, naming the GitHub login stamped as the `assignee` on every record this agent routes into `human_review` — empty disables the stamp, and the controller's `HUMAN_ASSIGNEES` set must name the same login or the stamp is wiped on the next result write (see § 7.1).

## 5.2 Outputs
Branch + PR on target repo (draft by default; ready when `PR_TARGET: ready`; carrying `AUTO_MERGE_LABEL` when set); task body sections; `AgentResult` JSON on stdout (executor round-trips to frontmatter via Kafka); on any result whose `NextPhase` is `human_review`, the task frontmatter gains `assignee: <HUMAN_REVIEW_OWNER>` and `assignee_reassigned_by: <step name>` — the declaration the controller's operator-owned-assignee guard requires before it honours a differing assignee, and consumes once applied (see § 7.1).

## 5.3 Idempotency
`ShouldRun` always true; replay guard inside `Run` (dark-factory pattern): existing `## <Section>` → re-route without redoing side effects. Execution crash-window guard: branch name is deterministic — if `gh pr list --head fix/update-go-<sha:7>` finds an open PR, adopt it and write `## Result` instead of re-pushing. Same task replayed → same branch, same PR, no duplicates. When no open PR exists but `fix/update-go-<sha:7>` is already on the remote (crash between push and PR create), execution clones that branch and opens a draft PR from it instead of re-pushing; it covers vuln-fix runs too.

## 5.4 Concurrency
Executor: one Job per (task, phase). Fleet sweeps parallelize across tasks — bounded by namespace ResourceQuota. Per-repo serialization guaranteed by task dedup on `(owner, repo, head_sha)`.

# 6. Operations

- **6.1 Scheduling:** task-driven only (no cron in the agent).
- **6.2 Resources:** CPU 2 / mem 4Gi / ephemeral 10Gi (Go build+test+module cache + Claude config) / Job activeDeadline 30 min. Higher than plain Claude agents — this pod compiles and tests real repos.
- **6.3 Cost:** ~100–300k tokens/task (Sonnet, planning + execution incl. repair loops) ≈ $0.5–1.5/task; a 44-task sweep ≈ $20–60/month at monthly cadence — acceptable vs ~3h operator time. ai_review costs zero tokens (pure Go).
- **6.4 Observability:** glog per phase; pushgateway `libmetrics.NewJobMetrics` grouped `agent`+`task_type` under a per-lane job name `agent_job_<SERVICE_NAME>` (a `service` grouping label would collide with the `github_api_*` counters' own `service` label and the pushgateway client would fail the whole push, so the lanes sharing this binary push to distinct groups by job name); per-caller GitHub API counters `github_api_calls_total` and `github_api_rate_limited_total` (labels `service`, `credential` = App id, `bucket`, `outcome`/`class`, `cluster`) recorded at the REST transport (per round trip, bucket from the request path) and at the `gh` exec boundary (per invocation, bucket from the subcommand arguments), pushed on the per-run registry at exit; log lines include repo + phase + gate target + exit.
- **6.5 Kill switch:** `kubectlquant -n <stage> delete config agent-github-update-go` (< 2 min; no Jobs spawn thereafter).
- **6.6 Rollout:** dev CRD → e2e on one triggered task → deferred-path exercises (goal SC3) → ≥3 clean runs → prod CRD.

# 7. Safety

## 7.0 Consent gates (capability removal)
- **Claude has no git/gh capability at all** (execution refinement, 2026-07-21): the LLM's tool scope is file-edit + go/make only; every git/PR side effect lives in the pure-Go step around the `GitOps` seam — never-tag/never-push is structural for the LLM, not prompt-enforced; the pull-request target (`draft` or `ready`) is a deployment setting resolved in Go before the LLM runs, so the LLM cannot influence it either way.
- No tag can leak: no code path calls `Tag`; the only push helper hardcodes `--no-follow-tags` + pushes `HEAD:refs/heads/<branch>` (learning #2; releaser's `Tag`/`--atomic` shape deliberately NOT ported).
- No merge, no flip: the agent still cannot merge and still cannot change the draft-ness of an already-open pull request — no code path invokes `gh pr ready`/`gh pr merge` (mirrors dark-factory-agent).  PR creation target is chosen once, at creation time, from `PR_TARGET` (`draft` default, `ready` opt-in).  **reversed 2026-08-15**: the draft-only rule recorded here is now operator-configurable; the merge and flip prohibitions stand.
- **Auto-merge-on-policy is distinct from agent-initiated merge (decision 2026-08-18, see task [[Add Per-PR autoMergeOnGreen for End-to-End Agent PR Flow]])**: GitHub-native auto-merge — a ruleset-protected branch with required status checks + approvals where GitHub's policy engine executes the merge — does not violate the never-merge boundary above. The agent's capability set is unchanged: it still has no code path invoking `gh pr merge` (with or without `--auto`), `gh pr ready`, or `Tag`. The merge is performed by GitHub policy, not by the agent. Corollary constraint: the per-PR auto-merge opt-in (label / PR-body marker / config flag) must be detected and armed **outside** the agent's tool scope — the agent must never call `gh pr merge --auto` on its own PR, or the "no code path invokes `gh pr merge`" invariant breaks. Opt-in detection belongs to the controller/watcher side.
- No workflow edits: committed-files guard rejects `.github/workflows/**` before push (releaser `guardCommittedFiles` shape) AND the App lacks Workflows permission (D3) — belt + suspenders.

## 7.1 Error handling
Per platform doctrine (spec 039): agent emits `Status: failed`/`needs_input` + message; **controller** owns the envelope (clear `assignee`, set `previous_assignee: github-update-go-agent`, append `## Failure`; phase+status untouched). Agent never writes `## Failure`, never mutates assignee/status, never emits `NextPhase: human_review` on failure.

**Carve-out — the success-path human owner (2026-10-31).** Everything above governs the **failure** path, where the controller owns the envelope. It is not a licence to leave a *successful* hand-off unowned, which is what happened: the controller's `human_review` chokepoint clears the agent's assignee so an agent cannot keep a record it parked, and nothing wrote a human back in — so a record whose PR was still open sat in neither a human's queue nor any agent's (9 such records measured 2026-10-31). `NewHumanReviewOwnerStep` therefore stamps `assignee: <HUMAN_REVIEW_OWNER>` plus `assignee_reassigned_by` on any result whose `NextPhase` is `human_review`. The boundary is unchanged in the three ways that matter: the wrapper never **clears** an assignee, never touches `status` or `phase`, and never turns a non-`human_review` result into one. **One deliberate exception to the "failure path is untouched" framing:** `failInvalidConfig` (`pkg/steps_planning.go`) returns `Status: failed` *together with* `NextPhase: human_review` — a malformed `.maintainer.yaml` is a park a person must resolve — so that result **is** stamped. The doctrine above is about the controller owning the envelope of a *terminal* failure; a failed step that hands off to `human_review` is a hand-off, and it needs an owner like any other. `assignee_reassigned_by` is load-bearing — agent-task-controller's operator-owned-assignee guard discards a differing incoming assignee without that declaration, so omitting it turns the stamp into a silent no-op. `HUMAN_REVIEW_OWNER` unset disables the stamp (the unconfigured default), and both entry points warn at startup. The stamp is only retained because the controller's `HUMAN_ASSIGNEES` set names the same login — the two halves ship together. Concrete scenarios:
- Unfixable CVE found → planning `needs_input` "CVE-X, CVE-Y have no fixed version — suppress with justification or hold" (D4)
- Gate red after full pipeline → execution `failed` + failing target/tail (resume = execution, learning #6)
- Clone 401/403 → `failed` "git auth failure — check App installation for <repo>"
- Nested module (`backup → service/`) → planning `needs_input` (operator handles; out of scope)
- Task frontmatter carries no usable `task_identifier` (absent, non-string, empty or not a canonical UUID) → execution `failed` with `error_category: missing_task_identifier`, **before any clone**, and no PR is opened. Amendment 2026-12-04: the body's `Task:` line is the only thing binding a PR to a task, so an unusable id must fail closed rather than open an unbound PR — the previous omit-and-continue behaviour put 32 unattributable rows into the open population from this one fleet. The category is set directly by the step (like `unexpected_diff`), not by `ClassifyError`: there is no stderr fragment. The message names the frontmatter keys present and the value's type, so an empty read routes to whichever repo re-rendered the task.
- Retry cap: default 3/phase (controller-owned).

## 7.2 Security
- **App auth (7.2a/7.2b):** App pair per stage — Contents R/W, Pull requests R/W, Metadata R, no Workflows, webhook off; dev installed on canary repo only, prod on `bborbe/*`.

  | Stage | App | App ID | Installation ID | PEM |
  |---|---|---|---|---|
  | dev | `Ben's Go Updater Dev` (created 2026-07-21; installed on `bborbe/go-skeleton` only) | `4355227` | `148020867` | [TeamVault VOzzoO](https://teamvault.benjamin-borbe.de/secrets/VOzzoO/) |
  | prod | `Ben's Go Updater` (created 2026-07-21; installed on **All repositories**) | `4355244` | `148021284` | [TeamVault 9L6eKO](https://teamvault.benjamin-borbe.de/secrets/9L6eKO/) | PEM in Teamvault; App ID / Installation ID in CRD env. Ephemeral Job mints IAT once at startup: `resolveAuth` (lift from `github-dark-factory-agent` `main.go:264` — `githubapp.MintIAT` on `context.WithTimeout(WithoutCancel(ctx), 30s)`), then `os.Setenv("GH_TOKEN", …)` + `githubauth.NewGhAuthSetupGit(...)` with allowlisted subprocess env (`GH_TOKEN`,`HOME`,`PATH`). Raw `GH_TOKEN` accepted only for local `cmd/run-task`.
- **Arbitrary code execution is inherent:** the gate runs the target repo's Makefile in-pod with `GH_TOKEN` in env. Acceptable: own repos at master HEAD only. Future hardening: NetworkPolicy egress ([[Improve Agent Security]]).
- No secrets in task bodies or PR bodies; token scrubbed from errors (lift `scrubToken`).
- **Claude auth:** OAuth config on PVC mounted at `CLAUDE_CONFIG_DIR` = image `HOME/.claude` (`/home/claude/.claude`, agent-claude template); `oauth-probe` task type + [[Agent - Refresh Claude OAuth Login]] runbook apply; `GH_TOKEN` threaded into the Claude subprocess env (allowlisted) so `gh pr create` works inside the step.

## 7.3 Assumptions
Target repo: single Go module at root; Makefile with ≥1 gate target among `precommit`/`check`/`vulncheck` (fleet shape: `check: lint vet errcheck vulncheck osv-scanner gosec trivy`); CHANGELOG.md with `## Unreleased` convention (or `changelog: from-commits` in `.maintainer.yaml` with no `## Unreleased` heading — the entry is the conventional commit subject); `.maintainer.yaml` releaser integration (versioning on merge). **Tooling:** most scanners/linters run via `go run tool@$(VERSION)` from the repo's Makefile — the pod needs GOPROXY egress + module cache space, and the image needs **trivy**, **openssl** and **shellcheck** (system binaries), `jq`, `column`, plus go/make/git/gh/node+claude-code. ⚠️ **This list is an assumption that has been falsified four times** — `npm` (bborbe/backup, 2026-08-19), the X11 dev headers (bborbe/beactive, 2026-08-30), `openssl` (bborbe/agent-claude, 2026-10-14), and `shellcheck` (bborbe/github-dark-factory-agent, 2026-11-15). A repo whose gate shells out to a binary outside this list cannot pass, and nothing surfaces it until a real gate run reaches that target. When it happens, add the package to the `Dockerfile`'s `alpine` stage **and** to this list. Violations → `needs_input`, not crash.

## 7.4 Data privacy
Own public/private repos; no third-party data; no LLM provider involved (D1).

# 8. Acceptance

## 8.1 Per-phase
- planning: `## Plan` valid `PlanOutput` JSON on a real repo; park path fires on synthetic `Fixed: N/A` finding
- execution: PR open (draft by default; ready when `PR_TARGET: ready`), gate exit 0 on branch, changelog entry (conventional commit subject on a from-commits target, else CHANGELOG bullet under `## Unreleased`), `git ls-remote --tags` unchanged
- ai_review: `## Review` all-true on the happy path; seeded broken check (e.g. deleted PR) → `approved: false` + park; an already-MERGED PR is accepted as shipped (routes human_review, no re-file)

## 8.2 Overall
Goal [[GitHub Update Go Agent - Base]] SC1–SC5 + DoD verbatim (autonomous e2e, prototype parity, deferred paths, replay idempotency, metrics; design doc committed, CRD dev→prod, kill switch rehearsed, App pair created, vault synced).

## 8.3 Verification
```bash
cd github-update-go-agent && make precommit                     # unit + build
GH_TOKEN=… TASK_FILE=cmd/run-task/dummy-task.md go run ./cmd/run-task --phase planning
# dev e2e: /github-update-go-repo-trigger bborbe/go-skeleton → observe Job:
kubectlquant -n dev logs job/agent-github-update-go-<id>
gh pr view <n> --repo bborbe/go-skeleton --json state,isDraft   # OPEN + true
```

## 8.4 Rollback
Kill switch (6.5) → revert CRD image tag → remove CRD + deprecate assignee.

# 9. Build-fix lane

The build-fix lane (`pkg/steps_fix_planning.go`, `pkg/steps_fix_execution.go`, `pkg/steps_fix_review.go`) classifies and repairs a red build without an operator.

### Log evidence

`truncateToLines` bounds the log handed to the diagnosis model to a **diagnosis-sized log tail**: at most 200 lines.

- The retained end is the **tail** — a CI job log's failing step is at the end (`gh run view --log-failed` returns the failed job in execution order), so runner provisioning and checkout lead the log and the failure trails it.
- When earlier lines are dropped, the evidence is prefixed by a marker naming the **dropped** count (e.g. `... (449 lines dropped)`), so a truncated head is distinguishable from a truncated tail.
- The bound stays at **200** lines; an input already within the bound is returned verbatim, with no marker.

# Related

- Goal: [[GitHub Update Go Agent - Base]] · Identity: [[GitHub Update Go Agent]] · Learnings: [[GitHub Update Go Prototype Learnings]]
- Guides: [[Agent Design Guide]] · [[Go Agent Implementation Guide]] · [[Agent Task File Contract]] · [[Agent Phase Dispatch Guide]] · [[Mixed-Shape Pattern B Agents]] (D1 is a textbook instance: Claude where judgment/repair pays, pure-Go verifier)
- Source repos: `agent-claude` (skeleton) · `github-dark-factory-agent` (auth/git/push lift) · `updater` (pipeline semantics ported in D2)
- Repair-playbook sources: [[Exclude a No-Fix Vulnerability Across the Fleet]] (park→suppress operator flow + `add-vuln-ignore.sh`) · [[Go Vulnerable Indirect Dep - Bump Parent vs Pin]] · [[Go Directive Pins CI Toolchain for Stdlib Vulncheck]] · `coding/docs/go-mod-dependency-fix-guide.md` · [[Go - Update Version]] · [[Go - Update Single Dependency in Multi-Module Project]]
