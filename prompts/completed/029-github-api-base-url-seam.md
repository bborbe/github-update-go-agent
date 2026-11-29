---
status: completed
summary: Added GITHUB_API_BASE_URL override to the fleet lister/file fetcher, maintainer-config fetcher and GH token preflight constructors, with tests proving the production constructors reach a stub and that unset behaviour is unchanged
execution_id: github-update-go-agent-seam-exec-029-github-api-base-url-seam
dark-factory-version: v0.198.17
created: "2026-11-29T21:10:00Z"
queued: "2026-11-29T22:09:55Z"
started: "2026-11-29T22:15:35Z"
completed: "2026-11-29T22:24:43Z"
---

<summary>
- Every rate-limited GitHub client this agent builds now reads its API base from GITHUB_API_BASE_URL
- Unset, behaviour is unchanged — the variable is purely additive
- The token preflight derives its /rate_limit URL from the same variable, so one override cannot redirect one client and leave the other on real GitHub
- A probe of the REST clients can point them at a stub server without changing what they do when the variable is unset
- The existing test-only constructors that already accept an explicit base keep their signature
</summary>

<objective>
Make the GitHub API base URL configurable through `GITHUB_API_BASE_URL` on every production client constructor, so a rate-limit probe can redirect the agent at a stub server without changing what it does when the variable is unset.
</objective>

<context>
Read `docs/design.md` for the agent's design. The coding conventions that apply here are `go-factory-pattern.md` §9.5, `go-composition.md` and `go-testing-guide.md`.

**The consumer of this seam** is the rate-limit probe recorded on the Obsidian task page *Make the Seven Client-Bearing GitHub Agents Back Off and Retry Instead of Stopping* (its SC2 and the `GITHUB_API_BASE_URL` subtask): a stub reached as `http://api.github.com:8080/` returns `429` + `Retry-After: 1` once then `200`, and the agent's own log must show a `retry attempt=` line. Without this seam the probe has no producer and SC2 cannot be evidenced.

Three production constructors build a GitHub client against a hardcoded base:

- `pkg/fleet_source.go` — `NewGitHubRepoLister(token)` (~line 70) and `NewGitHubRepoFileFetcher(token)` (~line 77) both delegate to `newGitHubRepoListerWithBase` / `newGitHubRepoFileFetcherWithBase` with the constant `fleetAPIBase` (`https://api.github.com`, line 39).
- `pkg/maintainerconfig/fetcher.go` — `NewHTTPFetcher(token)` (~line 90) hardcodes `apiBase: "https://api.github.com"` and passes the same literal to `retryTransportFor`.
- `pkg/steps_gh_token.go` — `NewGHTokenCheckStep(ghToken)` (~line 50) passes the constant `rateLimitURL` (`https://api.github.com/rate_limit`, line 22).

Each package also has a test seam that takes an explicit base — `newGitHubRepoListerWithBase`, `newGitHubRepoFileFetcherWithBase`, `newHTTPFetcherWithBase`, `newGHTokenCheckStep`. **Those keep their explicit argument and must not read the environment.** They are how the existing tests point at `httptest`.

**Why an environment variable and not `hostAliases` alone:** redirecting DNS still leaves the request URL on `https://api.github.com`, and a stub cannot present a certificate the pod trusts. Pointing the base at `http://api.github.com:8080/` keeps the **hostname** as `api.github.com`, which matches the production request shape, while carrying plain HTTP to the stub.

`retryTransportFor` already appends the base URL's hostname to `RetryHosts` (`pkg/fleet_source.go:120`, `pkg/maintainerconfig/fetcher.go:120`), so a stub on any host **is** retried — keeping the `api.github.com` hostname is about reproducing the production request, not about making the retry match.

**Deliberately out of scope — the startup IAT mint and the `gh` CLI path.** `githubauth.Config.BaseURL` is a GitHub API call, but `main.go` never populates it and the stub cannot mint an installation token, so redirecting the mint would fail the agent before it ever reached the retry layer. Likewise `pkg/installation_scope.go` (`gh api /installation/repositories`) and `pkg/gh_cli.go` (`gh pr create`) shell out to `gh`, which has no base-URL override for `api.github.com`. Leave both on real GitHub and say so in the completion report.

`pkg/fleet_source.go` and `pkg/steps_gh_token.go` are both **package `pkg`**, so they share one helper. `pkg/maintainerconfig` is a separate package and needs its own.

**Deliberate deviation from the config-injection pattern.** `go-factory-pattern.md` §9.5 and `go-composition.md` put an env-derived value in `main.go` and pass it down as a constructor parameter. This prompt reads it inside the constructors instead, because requirement 7 forbids touching `main.go`. That is the intended shape here — do **not** move the read into `main.go` or add a constructor parameter.
</context>

<requirements>
1. In `pkg/fleet_source.go`, add (and add the `os` / `strings` imports as needed):

   ```go
   // githubAPIBaseFromEnv returns the GitHub REST API base, overridable by
   // GITHUB_API_BASE_URL. Unset, it is fleetAPIBase and behaviour is unchanged.
   //
   // The override exists so a controlled rate-limit probe can point the client
   // at http://api.github.com:8080/, keeping the api.github.com hostname while
   // carrying plain HTTP to a stub.
   //
   // A trailing slash is trimmed: every caller concatenates a path that already
   // begins with "/", so an untrimmed base would build "//repos/...".
   func githubAPIBaseFromEnv() string {
       if v := os.Getenv("GITHUB_API_BASE_URL"); v != "" {
           return strings.TrimSuffix(v, "/")
       }
       return fleetAPIBase
   }
   ```

   and change `NewGitHubRepoLister` and `NewGitHubRepoFileFetcher` to pass `githubAPIBaseFromEnv()` instead of `fleetAPIBase`. Do **not** change `newGitHubRepoListerWithBase` / `newGitHubRepoFileFetcherWithBase` / `newFleetHTTPClient` — they keep their explicit `apiBase` parameter.

2. In `pkg/steps_gh_token.go`, add (and add the `os` / `strings` imports as needed):

   ```go
   // rateLimitURLFromEnv derives the token-check endpoint from the same
   // GITHUB_API_BASE_URL override the REST clients read, so one variable moves
   // both. A preflight left on real GitHub would fail the agent before the REST
   // call ever reached the stub.
   func rateLimitURLFromEnv() string {
       if v := os.Getenv("GITHUB_API_BASE_URL"); v != "" {
           return strings.TrimSuffix(v, "/") + "/rate_limit"
       }
       return rateLimitURL
   }
   ```

   and change `NewGHTokenCheckStep` to pass `rateLimitURLFromEnv()`. Keep the `rateLimitURL` constant — it is the unset default and its doc comment explains why the endpoint is free. Do **not** change `newGHTokenCheckStep`.

3. In `pkg/maintainerconfig/fetcher.go`, add a package-local helper (and add the `os` / `strings` imports as needed):

   ```go
   // apiBaseFromEnv returns the GitHub REST API base, overridable by
   // GITHUB_API_BASE_URL. Unset, it is the production base and behaviour is
   // unchanged. A trailing slash is trimmed for the same reason as
   // pkg.githubAPIBaseFromEnv.
   func apiBaseFromEnv() string {
       if v := os.Getenv("GITHUB_API_BASE_URL"); v != "" {
           return strings.TrimSuffix(v, "/")
       }
       return "https://api.github.com"
   }
   ```

   and change `NewHTTPFetcher` to read it **once** and use that value for both the `apiBase` field and the `retryTransportFor(...)` argument, so the two cannot disagree:

   ```go
   func NewHTTPFetcher(token string) Fetcher {
       apiBase := apiBaseFromEnv()
       return &httpFetcher{
           client: &http.Client{
               Timeout:   fetchTimeout,
               Transport: retryTransportFor(apiBase),
           },
           token:   token,
           apiBase: apiBase,
       }
   }
   ```

   Do **not** change `newHTTPFetcherWithBase`.

4. Add tests. For each package, drive the **production** constructor with `GITHUB_API_BASE_URL` set to an `httptest` server and assert the request reached the stub — a test that only exercises the `*WithBase` seam proves nothing about what the deployed binary reads. Use `GinkgoT().Setenv`. Cover:
   a. `pkg`: `NewGitHubRepoLister("")` and `NewGitHubRepoFileFetcher("")` each reach the stub.
   b. `pkg`: `NewGHTokenCheckStep("tok")` reaches `<stub>/rate_limit` — assert the request path.
   c. `pkg/maintainerconfig`: `NewHTTPFetcher("")` reaches the stub.
   d. **Trailing-slash base.** Repeat 4a, 4b and 4c with `GITHUB_API_BASE_URL` set to the stub URL **plus a trailing `/`**, and assert the request path is `/repos/...` for the file fetchers, `/installation/repositories` for the lister, and `/rate_limit` for the token step — never `//...`. `httptest` URLs carry no trailing slash, so without this case all three trims are untested. **Use a bare `http.HandlerFunc`, not `http.ServeMux`:** Go's mux 301-redirects `//repos` to `/repos`, so a mux stub would pass even with the trim missing.
   e. **Unset defaults.** Assert `githubAPIBaseFromEnv()` returns `https://api.github.com` and `rateLimitURLFromEnv()` returns `https://api.github.com/rate_limit` when the variable is empty. Expose both through `pkg/export_test.go`; expose `apiBaseFromEnv` through `pkg/maintainerconfig/export_test.go` and assert it returns `https://api.github.com`. Do not assert the `maintainerconfig` default by issuing a request — the external test package cannot observe the host without hitting real GitHub inside `make precommit`.
   f. **The explicit-base seams ignore the environment.** With `GITHUB_API_BASE_URL` set to a bogus URL, assert `newGitHubRepoListerWithBase` / `newHTTPFetcherWithBase` / `newGHTokenCheckStep` still use the base they were handed.

   Match the surrounding Ginkgo v2 / Gomega style.

5. Update `CHANGELOG.md` with one `## Unreleased` bullet describing the seam and stating that unset behaviour is unchanged. If no `## Unreleased` section exists, create one directly above the newest released `## vX.Y.Z` heading; do not rename or renumber any released heading.

6. Add one row to the `## Env Vars` table in `README.md`: `GITHUB_API_BASE_URL`, default `https://api.github.com`, exists for rate-limit probes (redirects the GitHub REST clients and the token preflight at a stub).

7. Do not change request building, pagination, header sets, error wording, sentinel errors, client `Timeout` values, the `gh` CLI path (`pkg/gh_cli.go`), or any exported signature other than the constructor bodies named above. Do not touch `githubauth` or `main.go`.

8. Before finishing, re-run `<verification>` and confirm it passes; then walk each numbered requirement against the change and report any that is unmet, including confirmation that the IAT mint and the `gh` CLI path were left alone and why.
</requirements>

<constraints>
- Do NOT commit — dark-factory handles git
- Existing tests must pass unchanged — that is the additive-behaviour evidence
- Allowed files: `pkg/fleet_source.go`, `pkg/steps_gh_token.go`, `pkg/maintainerconfig/fetcher.go`, their test files, `pkg/export_test.go`, `pkg/maintainerconfig/export_test.go`, `CHANGELOG.md`, and the one documentation file from requirement 6
- Do not touch `pkg/gh_cli.go`, `pkg/target_go.go`, `pkg/osv_fetcher.go`, `pkg/githubauth/`, or `main.go`
- Do not add a dependency — `os` and `strings` are stdlib
- Do not read the environment in any `*WithBase` / `*WithURL` seam
</constraints>

<verification>
Run `ROOTDIR=/workspace make precommit` -- must pass.
</verification>
