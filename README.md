# GitHub Update Go Agent

Pattern B agent that consumes `github-update-go` tasks and lands a pull request bringing a Go repo to current toolchain + dependencies with zero open fixable vulnerabilities and a green repo gate (`make precommit` / `make check`) — draft by default, ready for review when the deployment sets `PR_TARGET: ready`. Claude-driven planning + execution (update sequence + repair-to-green), pure-Go ai_review verifier. Unfixable findings park the task for the operator — the agent never auto-suppresses, never tags, never merges, and never changes the state of a pull request that already exists.

Full design: [docs/design.md](docs/design.md). Built from the [bborbe/agent-claude](https://github.com/bborbe/agent-claude) template.

## How It Works

1. Agent pipeline ([[task/controller]] → Kafka → [[task/executor]]) spawns a K8s Job with the `github-update-go-agent` image.
2. The Job receives `TASK_CONTENT`, `TASK_ID`, `BRANCH`, `ALLOWED_TOOLS`, `MODEL`, etc. via env vars.
3. `main.go` assembles the prompt via `lib/claude` (embedded `workflow.md` + `output-format.md` + task content).
4. Runs `claude --print --output-format stream-json` with the allowed tools.
5. Parses the JSON result and publishes to Kafka via `lib/delivery.KafkaResultDeliverer` (when `TASK_ID` set), or falls back to `NoopResultDeliverer` for local runs.

## Env Vars

| Var | Required | Default | Purpose |
|---|---|---|---|
| `TASK_CONTENT` | yes | — | Raw task markdown |
| `BRANCH` | yes | — | `dev`/`prod` — used as Kafka topic prefix |
| `TASK_ID` | no | — | Required when publishing results via Kafka |
| `MODEL` | no | `sonnet` | `sonnet` or `opus` |
| `PR_TARGET` | no | `draft` | `draft` or `ready` — how the agent opens pull requests. Unset behaves exactly as before: drafts only |
| `AUTO_MERGE_LABEL` | no | — | PR label applied at creation (`gh pr create --label <value>`) to opt into GitHub-native auto-merge (e.g. `auto-merge`). Empty (default) adds no label. Never-merge boundary held: the agent only labels, it never calls `gh pr merge` |
| `ALLOWED_TOOLS` | no | — | Comma-separated Claude tool allowlist (e.g. `Read,Grep,Bash`) |
| `AGENT_DIR` | no | `agent` | Directory containing `.claude/CLAUDE.md` guardrails |
| `CLAUDE_CONFIG_DIR` | no | — | Claude Code OAuth config directory (PVC mount) |
| `ENV_CONTEXT` | no | — | Comma-separated `KEY=VAL` pairs injected into the prompt |
| `CLAUDE_ENV` | no | — | Comma-separated `KEY=VAL` pairs passed to the Claude CLI subprocess |
| `KAFKA_BROKERS` | no | — | Required when `TASK_ID` is set |
| `SENTRY_DSN` | no | — | Error reporting |
| `GITHUB_API_BASE_URL` | no | `https://api.github.com` | Override the GitHub REST API base. Exists for rate-limit probes: redirects the GitHub REST clients (fleet lister/file fetcher, maintainer-config fetcher) and the token preflight at a stub. Unset behaves exactly as before |
| `SERVICE_NAME` | no | `github-update-go-agent` | Deployed workload name stamped on the `service` label of the `github_api_*` counters and on the Pushgateway job name (`agent_job_<SERVICE_NAME>`), so the lanes sharing this binary (`github-update-go-agent`, `build-fix-agent`, `vuln-fix-agent`, `github-fleet-scan`) report under their own name |
| `CLUSTER` | no | `nuke` | Cluster name stamped on the `cluster` label of the `github_api_*` counters |

## Metrics

The binary pushes a per-run Prometheus registry to the Pushgateway (`PUSHGATEWAY_URL`) at exit, grouped `agent` + `task_type` under a per-lane job name `agent_job_<SERVICE_NAME>` (the `github_api_*` counters already carry a `service` label, so a `service` grouping label would collide with it and the pushgateway client would fail the whole push).

| Metric | Labels | Meaning |
|---|---|---|
| `github_api_calls_total` | `service`, `credential`, `bucket`, `outcome`, `cluster` | GitHub API calls: one increment per REST round trip (including transport errors) and per `gh` invocation. `bucket` (`core`\|`search`\|`graphql`) is derived from the REST request path or the `gh` subcommand arguments; `outcome` is `success` or `error`; `credential` is the GitHub App id, never a token |
| `github_api_rate_limited_total` | `service`, `credential`, `bucket`, `class`, `cluster` | GitHub rate-limit rejections on the REST path: 429, or 403 with `X-RateLimit-Remaining: 0` or a `Retry-After` header. `class` is currently always `unclassified` |

The `gh` counter counts invocations, not the HTTP round trips `gh` makes inside one invocation (pagination, retries). Each run starts a fresh registry, so counters reset every run and `increase(...[1h])` reads the Pushgateway's last push.

## Creating a New Agent

To add a domain-specific agent that reuses this binary:

1. Create a task file in OpenClaw vault with `assignee: claude-agent` (or a new assignee routed to this image via a Config CRD).
2. Mount a PVC or Secret containing the domain-specific `.claude/CLAUDE.md` and any API credentials.
3. Set `ALLOWED_TOOLS` on the Config CRD to the minimum tools the agent needs.
4. Set `ENV_CONTEXT` to inject domain context (e.g. API URLs) into the prompt without modifying the binary.

### Config CRD env pattern

The `Config` CRD's `spec.env` map becomes pod env vars, which `main.go` consumes via struct tags. Example from `k8s/github-update-go-agent.yaml`:

```yaml
spec:
  env:
    ALLOWED_TOOLS: WebSearch,WebFetch,Read,Grep
```

Tune `ALLOWED_TOOLS` per task shape (minimum viable set):

| Task shape | Minimum tools |
|---|---|
| Web research | `WebSearch,WebFetch,Read,Grep` |
| Vault I/O via scripts | `Bash(scripts/vault-read.sh:*),Bash(scripts/vault-write.sh:*),Bash(scripts/vault-list.sh:*),Grep` |
| API query via script | `Bash(scripts/trading-api-read.sh:*),Grep` |
| Code edit | `Read,Write,Edit,Grep,Glob,Bash(go:*),Bash(make:*)` |

Prefer constrained `Bash(path:*)` forms over bare `Bash` to minimize shell attack surface.

### Claude subprocess env allowlist

`lib/claude/claude-runner.go` strips pod env down to a safe allowlist (`HOME,PATH,USER,TZ,...`) before spawning `claude`. Custom env vars (API URLs, credentials) **must** be threaded explicitly via `ClaudeRunnerConfig.Env map[string]string` in `main.go`. Don't expect pod env to reach Claude by default. See `docs/` for precedent (trade-analysis commit `1ccfa674cf`).

## Local Quick Test

```bash
cd $HOME/code/agent/agent/claude
go run . \
  --task-content "$(cat /path/to/task.md)" \
  --model sonnet \
  --allowed-tools "Read,Write,Edit,Bash,Grep,Glob" \
  --agent-dir agent \
  --branch dev
```

Skips K8s, task controller, task executor, git writeback. Useful for iterating on prompts.

For the in-repo local test harness (`cmd/run-task`, dummy task + Makefile
targets), see `cmd/run-task/README.md` — it documents two gotchas that break
local runs silently:

- `-claude-config-dir` / `CLAUDE_CONFIG_DIR` must point at a separately
  logged-in config dir, e.g. `-claude-config-dir=$HOME/.claude-agent`. An
  empty/default value — or one inherited from the shell as `$HOME/.claude` —
  switches the `claude` CLI from macOS Keychain credential lookup to
  config-dir lookup and fails with `Not logged in`.
- Unset session `ANTHROPIC_BASE_URL`, `ANTHROPIC_MODEL`, `ANTHROPIC_AUTH_TOKEN`
  before invoking locally
  (`unset ANTHROPIC_BASE_URL ANTHROPIC_MODEL ANTHROPIC_AUTH_TOKEN`). All
  three are CLI flags with an env-var fallback (`main.go`,
  `cmd/run-task/main.go`), so a value already exported in your shell (e.g.
  from another project's alt-provider routing) silently overrides the
  intended provider/model for this run.

## Build

Releases build automatically. `.maintainer.yaml` declares `dockerBuild: {autoBuild: true, destinations: [dockerhub, internal]}`: a release tag makes the prod `github-release-watcher` dispatch a BuildKit build Job that builds the tagged commit and pushes `docker.io/bborbe/github-update-go-agent:<tag>` and `docker.prod.nuke.benjamin-borbe.de:443/bborbe/github-update-go-agent:<tag>`. No manual publish step is needed for a release.

Two manual arms remain for scratch and dev builds from a checkout; both build the same image.

Local (the default) builds with the local Docker daemon, exactly as before:

```bash
make build
```

Both manual arms build with `-mod=mod`, so the image build resolves Go modules over the network: `vendor/` is no longer used and is excluded from the build context. The local arm therefore needs proxy access at `docker build` time, which it did not need while it vendored first.

Cluster builds inside the sun cluster as a Kubernetes Job and pushes to Docker Hub at `docker.io/bborbe/github-update-go-agent`:

```bash
make build BUILD_TARGET=sun REF=<sha> VERSION=<tag>
```

The cluster arm requires `VERSION` on the command line or in the environment; it refuses to fall back to the Makefile's default (the newest release tag), because that would replace a released image. `REF` must be the full 40-character SHA of a commit that is already on `origin`.

`make buca` (build, upload, clean) is local-only: it needs a local Docker daemon. The cluster arm pushes from inside the Job, so there is nothing to upload or clean locally.

The image is consumed by `bborbe/nuke`; its mirror step copies the Docker Hub tag into the private registry when the pin is bumped.

See [docs/design.md](docs/design.md) for the image and its deployment story.

## Links

Admin endpoints:
- Dev: <https://dev.quant.benjamin-borbe.de/admin/github-update-go-agent/setloglevel/3>
- Prod: <https://prod.quant.benjamin-borbe.de/admin/github-update-go-agent/setloglevel/3>

## Related

- `pkg/prompts/` — embedded prompts (`workflow.md`, `output-format.md`)
- `agent/.claude/CLAUDE.md` — default agent guardrails
- `docs/claude-oauth-setup.md` — seed PVC with Claude Code OAuth credentials
- `lib/claude/` — shared prompt assembly + Claude CLI invocation
- `lib/delivery/` — shared Kafka result publishing
- `task/controller/` — Obsidian→Kafka event source
- `task/executor/` — Kafka→K8s Job spawner
