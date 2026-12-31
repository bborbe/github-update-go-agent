// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os/exec"

	agentlib "github.com/bborbe/agent"
	claudelib "github.com/bborbe/agent/claude"
)

// Test-only exports for the external pkg_test package.
var (
	NormalizeCloneURLToHTTPS = normalizeCloneURLToHTTPS
	// NewGHTokenCheckStepForTest exposes the preflight's URL seam so pkg_test
	// can assert the step label on its escalations without hitting the real
	// GitHub API.
	NewGHTokenCheckStepForTest = newGHTokenCheckStep
	InjectToken                = injectToken
	PRCreateArgs               = prCreateArgs
	IsMissingLabelError        = isMissingLabelError
	// gh CLI retry seams: the bound constants and the retry loop, so pkg_test
	// can assert the wait cap, the attempt count, and the non-rate-limit
	// no-retry case without sleeping.
	GhRetryMaxAttempts       = ghRetryMaxAttempts
	GhRetryMaxWait           = ghRetryMaxWait
	GhRetryDefaultWait       = ghRetryDefaultWait
	RunGhWithRateLimitRetry  = runGhWithRateLimitRetry
	IsGhRateLimitFailure     = isGhRateLimitFailure
	GhRateLimitWait          = ghRateLimitWait
	TruncateToLines          = truncateToLines
	ParseScannerOutput       = parseScannerOutput
	DetectGateTargets        = detectGateTargets
	ScanGateTargets          = scanGateTargets
	LoadSuppressedVulnIDs    = loadSuppressedVulnIDs
	ValidatePlanAgainstTable = validatePlanAgainstTable
	FilterSuppressedVulns    = filterSuppressedVulns
	RenderScannerTable       = renderScannerTable
	// ParseAdvisoryBlock / AdvisoryFinding / CollapseExternalDuplicates expose
	// the external-advisory ingestion seams (spec 007) so pkg_test can assert
	// the frozen block contract, the `external:<source>` row label, and the
	// external-versus-scanner ID collapse.
	ParseAdvisoryBlock         = parseAdvisoryBlock
	AdvisoryFinding            = advisoryFinding
	CollapseExternalDuplicates = ScannerTable.collapseExternalDuplicates
	// BulkUpdateSection exposes the bulk-sweep prompt section so pkg_test can
	// assert that an advisory-carrying task never instructs the model to run
	// `go get -u ./...` — the sweep that overshoots the advisory's
	// fixed_version.
	BulkUpdateSection = bulkUpdateSection
	// ParseModuleList / ModuleForPackage expose the module-graph parse and the
	// longest-prefix package→module match (spec 007 DB6) so pkg_test can assert
	// the segment-boundary rule and the indirect-module resolution directly.
	ParseModuleList         = parseModuleList
	ModuleForPackage        = moduleForPackage
	ParkMessage             = parkMessage
	ReclassifyFixableParks  = reclassifyFixableParks
	ExtractToolResultBodies = extractToolResultBodies
	PlanningResultText      = planningResultText
	ScanPlanningOutput      = scanPlanningOutput
	RefuteEnvironmentClaim  = refuteEnvironmentClaim
	BuildYourMoveBody       = buildYourMoveBody
	WriteYourMoveSection    = writeYourMoveSection
	// BuildPRBodyForTest exposes buildPRBody so pkg_test can assert the PR body
	// carries the `Task: <uuid>` line the required task-link check parses.
	BuildPRBodyForTest = func(taskID string) string {
		return buildPRBody(
			taskID,
			&PlanOutput{GateTargets: []string{"test"}},
			&executionReport{},
			nil,
			nil,
		)
	}
	// HasWorkForScope / AppliesScope expose the scope-aware plan predicates so
	// pkg_test can assert the close decision is driven by the plan's structured
	// fields rather than the model's `outcome` label.
	HasWorkForScope = func(p *PlanOutput, scope UpdateScope) bool { return p.hasWorkForScope(scope) }
	// ValidatePlan exposes execution's plan-readiness guard so pkg_test can
	// assert it mirrors planning's scope-aware decision rather than the model's
	// outcome/HasWork labels. Accepts the unexported step via the exported
	// constructor return type and type-asserts.
	ValidatePlan = func(step agentlib.Step, md *agentlib.Markdown, scope UpdateScope) (*PlanOutput, error) {
		es, ok := step.(*executionStep)
		if !ok {
			return nil, fmt.Errorf("expected *executionStep, got %T", step)
		}
		return es.validatePlan(context.Background(), md, scope)
	}
	AppliesScope = func(p *PlanOutput, scope UpdateScope) { p.appliesScope(scope) }
	// ShouldClose exposes planning's close decision. This is the predicate the
	// bborbe/argument regression actually turned on — hasWorkForScope alone
	// behaved identically before and after the fix, so a test that only exercises
	// it would pass against the buggy code.
	ShouldClose = func(plan *PlanOutput, scope UpdateScope, repo string) bool {
		return (&planningStep{}).shouldClose(plan, scope, repo)
	}
	// PlanningRunnerForTest constructs a planningRunner with an injected log
	// sink — the sink is constructor-injected, never swapped package state.
	PlanningRunnerForTest = func(config claudelib.ClaudeRunnerConfig, sink func(context.Context, string)) *planningRunner {
		return &planningRunner{config: config, logSink: sink}
	}
	PlanningRunnerBuildCmd = func(r *planningRunner, ctx context.Context, prompt string) (*exec.Cmd, error) {
		return r.buildCommand(ctx, prompt)
	}
	// RecheckStale exposes execution's local re-check so pkg_test can assert
	// that a stale verdict is dropped when the module graph moved.
	RecheckStale = recheckStale
	// RemoveStaleIgnores exposes execution's stale-ignore removal so pkg_test
	// can drive it against a seeded repository and assert the produced diff.
	RemoveStaleIgnores = removeStaleIgnores
	// PlanHasWorkForScope exposes the plan's work predicate so pkg_test can
	// assert that a stale-ignore-only plan is work under every scope.
	PlanHasWorkForScope = func(p *PlanOutput, scope UpdateScope) bool {
		return p.hasWorkForScope(scope)
	}
	// NewOSVHTTPFetcherForTest points the OSV fetcher at an httptest server.
	NewOSVHTTPFetcherForTest = newOSVHTTPFetcherWithBase
	// Fleet-scan seams: the population partition and the two GitHub read
	// seams, so pkg_test can drive them against an httptest server.
	SelectPopulations               = selectPopulations
	NewGitHubRepoListerForTest      = newGitHubRepoListerWithBase
	NewGitHubRepoFileFetcherForTest = newGitHubRepoFileFetcherWithBase
	// GithubAPIBaseFromEnv / RateLimitURLFromEnv expose the GITHUB_API_BASE_URL
	// helpers so pkg_test can assert the unset defaults without a request.
	GithubAPIBaseFromEnv = githubAPIBaseFromEnv
	RateLimitURLFromEnv  = rateLimitURLFromEnv
	// WithdrawnOnly / RenderStaleBody expose the withdrawn-only stale filter and
	// the stale-task body so pkg_test can assert the filter never widens beyond
	// the withdrawn verdict and the body names every ID.
	WithdrawnOnly   = withdrawnOnly
	RenderStaleBody = renderStaleBody
	// BuildScanCommands / ScanFrontmatter expose the fleet scan's task builder
	// and envelope so pkg_test can assert the published shape (spec 012).
	BuildScanCommands = buildScanCommands
	ScanFrontmatter   = scanFrontmatter
)

// GhSubprocessEnvForTest exposes the gh subprocess env allowlist so pkg_test
// can assert the proxy variables pass through and nothing else leaks.
var GhSubprocessEnvForTest = ghSubprocessEnv

// Build-fix test exports: ParseFixPlanForTest, ShortSHAForTest, and
// SanitizeSlugForTest expose the build-fixer's unexported helpers so pkg_test
// can cover the diagnosis verdict grammar and spec-filename safety.
var (
	ParseFixPlanForTest = parseFixPlan
	ShortSHAForTest     = shortSHA
	SanitizeSlugForTest = sanitizeSlug
	// RunDiagnosisForTest exposes the build-fix planning step's diagnosis call
	// so pkg_test can assert the no-recoverable-JSON → needs_input escalation
	// (2026-09-02 c052eef incident) and the prose-recovery path end to end.
	RunDiagnosisForTest = func(step agentlib.Step, md *agentlib.Markdown, repo, episodeSHA string) (*FixPlanOutput, *agentlib.Result) {
		fs, ok := step.(*fixPlanningStep)
		if !ok {
			return nil, nil
		}
		return fs.runDiagnosis(context.Background(), md, repo, episodeSHA)
	}
	// BranchExistsOnOriginForTest exposes the spec-filing dedup pre-check so
	// pkg_test can assert a missing branch is NOT read as "already filed" —
	// regression for the pathspec-checkout false positive that skipped the push.
	BranchExistsOnOriginForTest = func(ctx context.Context, step agentlib.Step, repo, branch string) bool {
		es, ok := step.(*fixExecutionStep)
		if !ok {
			return false
		}
		return es.branchExistsOnOrigin(ctx, repo, branch)
	}
)

// LLMJSONProbe is the typed shape pkg_test uses to exercise
// parseJSONResponse's three extraction strategies without depending on
// PlanOutput/executionReport internals.
type LLMJSONProbe struct {
	Foo string `json:"foo"`
	Bar int    `json:"bar"`
}

// ParseLLMJSONProbe wraps the unexported generic parseJSONResponse,
// instantiated for LLMJSONProbe, so pkg_test can exercise it directly.
func ParseLLMJSONProbe(ctx context.Context, response string) (*LLMJSONProbe, error) {
	return parseJSONResponse[LLMJSONProbe](ctx, response)
}

// Target-go exports: the resolver, its workflow and go.mod parsers, the
// minor-line split and the release-index lookup, so pkg_test can cover the
// baseline resolution and the bump target without a live network.
var (
	ResolveTargetGo = resolveTargetGo
	TargetGoVersion = targetGoVersion
	CIGoBaseline    = ciGoBaseline
	GoDirective     = goDirective
	GoMinorLine     = goMinorLine
	LatestGoPatch   = latestGoPatch
	// TargetUnreachable exposes the no-work guard's predicate so pkg_test can
	// assert it fires only for a repo that is genuinely behind, never for one
	// that is already current on an old image.
	TargetUnreachable = targetUnreachable
	RepoGoDirective   = repoGoDirective
)

// SetToolchainVersionForTest pins the image-toolchain seam to version (e.g.
// "go1.27.3") and returns a func that restores the previous value. The
// unreachable-target defect only reproduces when the toolchain sits below the
// bump target, so a spec that relied on the host's real Go would pass or fail
// by machine.
func SetToolchainVersionForTest(version string) func() {
	previous := toolchainVersion
	toolchainVersion = version
	return func() { toolchainVersion = previous }
}

// SetGoReleaseIndexForTest points the release-index lookup at url and returns
// a func that restores the previous value.
func SetGoReleaseIndexForTest(url string) func() {
	previous := goReleaseIndexURL
	goReleaseIndexURL = url
	return func() { goReleaseIndexURL = previous }
}
