// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	agentlib "github.com/bborbe/agent"
	claudelib "github.com/bborbe/agent/claude"
	"github.com/bborbe/errors"
	domain "github.com/bborbe/vault/pkg/domain"
	"github.com/golang/glog"
	"github.com/google/uuid"

	"github.com/bborbe/github-update-go-agent/pkg/git"
	"github.com/bborbe/github-update-go-agent/pkg/prompts"
)

// branchPrefix is the deterministic work-branch prefix; the full branch is
// branchPrefix + ref[:7]. Determinism is the crash-window replay guard: a
// replayed task computes the same branch and adopts the existing PR instead
// of pushing a duplicate (design § 5.3).
const branchPrefix = "fix/update-go-"

// prTitle is the fixed PR title and commit subject on the hand-written
// changelog path (Stage-1 contract). A from-commits target replaces it with
// the conventional CommitSubject naming the bumped modules.
const prTitle = "update go module dependencies"

// FailDetail values for a bulk update that was deliberately not run. The
// prompt section keys off FailDetail (bulkUpdateSection), so these are the
// single source of truth for "skipped, and here is why".
const (
	// bulkSkippedGolangDetail marks the golang-only scope, which excludes
	// module dependencies entirely.
	bulkSkippedGolangDetail = "skipped: update_scope=golang"
	// bulkSkippedAdvisoryDetail marks an advisory-driven task, where the
	// targeted `go get <pkg>@<fixed_version>` is the whole bump.
	bulkSkippedAdvisoryDetail = "skipped: advisory-driven task"
	// bulkSkippedVulnDetail marks a vuln-scoped task (frontmatter `vulns`),
	// where the targeted bumps behind the listed advisories are the whole
	// change and a sweep would carry unrelated bumps.
	bulkSkippedVulnDetail = "skipped: vuln-scoped task"
)

// bulkMode records why the deterministic sweep did or did not run, and the
// task's listed advisory IDs when it is vuln-scoped. It is the input to the
// prompt section: advisoryDriven wins over vulnIDs (a task carrying both runs
// the advisory path).
type bulkMode struct {
	advisoryDriven bool
	vulnIDs        []string
}

// vulnScoped reports whether the task carries a non-empty `vulns` list.
func (m bulkMode) vulnScoped() bool { return len(m.vulnIDs) > 0 }

// claudeExecutionTimeout bounds the execution Claude sub-call. Without it the
// sub-call is bounded only by the Job's activeDeadlineSeconds (1800s), which
// is not a bound the Go step survives: the deadline kills the whole pod, so
// the gate re-run, commit, and push after this call never happen and work that
// already passed its gates is discarded (observed 2026-08-16 on bborbe/ip —
// gate_exit: 0, branch never pushed, no PR).
//
// The point of the timeout is therefore not just failing fast; it is returning
// control to Go while there is still Job budget left to act on the result.
// Same rationale as bulkUpdateTimeout: exceeding it is a failure, never a
// retry.
const claudeExecutionTimeout = 15 * time.Minute

// gateRepairTimeout bounds the single gate-repair Claude sub-call. The repair
// runs AFTER the execution sub-call and BEFORE the second deterministic gate
// run, so it is bounded for the same reason claudeExecutionTimeout is: the Job
// budget must still cover the second gate run plus commit/push/PR. Without a
// bound a slow repair eats the whole remaining budget and the verdict is lost
// even though the work may already be green.
//
// Exceeding it is a failure of that repair attempt only, never a retry: the
// second gate run is still the verdict.
const gateRepairTimeout = 5 * time.Minute

// workflowsPrefix is the forbidden commit path. The committed-files guard
// rejects it before push AND the GitHub App lacks the Workflows permission
// (design D3) — belt + suspenders.
const workflowsPrefix = ".github/workflows/"

// gateRepairReport is the small JSON the gate-repair Claude sub-call returns.
// Best-effort — the second deterministic gate run is the actual verdict.
type gateRepairReport struct {
	Notes   string `json:"notes"`
	Blocked string `json:"blocked"`
}

// executionReport is the small JSON the execution Claude sub-call returns:
// metadata about what it changed. Best-effort — the deterministic gate
// re-run is the actual verdict.
type executionReport struct {
	DepsUpdated int      `json:"deps_updated"`
	VulnsFixed  []string `json:"vulns_fixed"`
	Notes       string   `json:"notes"`
	Blocked     string   `json:"blocked"`
}

// executionStep implements agentlib.Step for the execution phase: a custom
// Go step embedding one Claude sub-call. All git/gh side effects are the Go
// step's — the Claude sub-call has NO git and NO gh tools (design § 7.0).
type executionStep struct {
	runner         claudelib.ClaudeRunner
	ops            git.GitOps
	gh             GhCli
	gate           GateRunner
	bulk           BulkUpdater
	ghToken        string `display:"length"`
	prTarget       PRTarget
	autoMergeLabel string
	defaultScope   UpdateScope
}

// NewExecutionStep wires the execution step with its seams: the Claude
// runner (repair + CHANGELOG sub-call), the GitOps seam (clone/branch/commit/
// push), the gh CLI seam (PR create + adopt), the gate runner (deterministic
// green-gate re-run), the bulk updater (deterministic `go get -u ./...` +
// `go mod tidy`, run in Go so the model cannot background it), and the default
// update scope (UPDATE_SCOPE env; frontmatter `update_scope` overrides per
// task). prTarget selects draft or ready.
func NewExecutionStep(
	runner claudelib.ClaudeRunner,
	ops git.GitOps,
	gh GhCli,
	gate GateRunner,
	bulk BulkUpdater,
	ghToken string,
	prTarget PRTarget,
	autoMergeLabel string,
	defaultScope UpdateScope,
) agentlib.Step {
	return &executionStep{
		runner:         runner,
		ops:            ops,
		gh:             gh,
		gate:           gate,
		bulk:           bulk,
		ghToken:        ghToken,
		prTarget:       prTarget,
		autoMergeLabel: autoMergeLabel,
		defaultScope:   defaultScope,
	}
}

// Name implements agentlib.Step.
func (s *executionStep) Name() string { return "github-update-go-execute" }

// ShouldRun always returns true; the replay guard lives inside Run
// (dark-factory pattern) so a crash-window replay can re-route without
// redoing side effects.
func (s *executionStep) ShouldRun(_ context.Context, _ *agentlib.Markdown) (bool, error) {
	return true, nil
}

// Run executes the update pipeline:
//  1. Replay guard — existing successful ## Result → re-route to ai_review.
//  2. Read ## Plan (must show in-scope work per hasWorkForScope, not the
//     model's labels) + frontmatter.
//  3. PR-adopt guard — open PR for the deterministic branch → adopt, write
//     ## Result, re-route (crash-window idempotency, design § 5.3).
//  4. Pushed-branch guard — fix/update-go-<ref:7> already on the remote with
//     no open PR (a prior run crashed between push and PR create) → clone the
//     pushed branch, open the PR from it at the configured target, write
//     ## Result outcome=opened, re-route to ai_review; no update, no gate, no
//     push. A lookup error falls through.
//  5. Resolve current default-branch HEAD at run start, CloneAtRef at it, +
//     SwitchNewBranch fix/update-go-<ref:7> (ref = pinned filing SHA —
//     replay guard).
//  6. Claude sub-call (file-edit + go/make only) — update + repair + CHANGELOG,
//     bounded by claudeExecutionTimeout. On failure the gates still decide:
//     green → salvage the work as a PR at PR_TARGET, red → Failed with the Claude
//     cause (see salvageAfterClaudeFailure).
//  7. Deterministic gate run of the plan's gate targets. A red target gets ONE
//     bounded Claude repair sub-call (gateRepairTimeout), then every target is
//     run again; red on that second run = Failed with the failing target +
//     output tail. A repair failure never decides the outcome — the second
//     gate run does.
//  8. No-effective-change guard — changed files empty or ⊆ {CHANGELOG.md}
//     (MVS no-op despite planning's has_work=true) → ## Result
//     outcome=no_update_needed, Done/NextPhase done, workdir discarded; no
//     commit/push/PR (go-skeleton PR #51 guard).
//  9. Changed/committed-files guard — reject .github/workflows/** edits.
//  10. Commit (explicit pathspec, bot identity) + Push (--no-follow-tags) +
//     gh pr create with the configured target.
//  11. ## Result → Done / NextPhase ai_review.
func (s *executionStep) Run(ctx context.Context, md *agentlib.Markdown) (*agentlib.Result, error) {
	if reroute := s.replayGuard(ctx, md); reroute != nil {
		return reroute, nil
	}

	repo, cloneURL, ref, err := s.extractFrontmatter(ctx, md)
	if err != nil {
		return s.fail(ctx, md, &ResultOutput{}, git.ErrorCategoryUnknown, err)
	}
	// Fail closed before any clone/update/gate work — see requireTaskIdentifier.
	if fail, err := s.requireTaskIdentifier(ctx, md); fail != nil || err != nil {
		return fail, err
	}
	updateScope, err := resolveUpdateScope(ctx, md, s.defaultScope)
	if err != nil {
		return s.fail(ctx, md, &ResultOutput{}, git.ErrorCategoryUnknown,
			errors.Wrap(ctx, err, "invalid update_scope"))
	}
	glog.V(2).Infof("execution: update_scope=%s repo=%s", updateScope, repo)
	plan, err := s.validatePlan(ctx, md, updateScope)
	if err != nil {
		return s.fail(ctx, md, &ResultOutput{}, git.ErrorCategoryUnknown, err)
	}
	branch := branchPrefix + ref[:7]
	if adopt := s.adoptExistingPR(ctx, md, repo, branch); adopt != nil {
		return adopt, nil
	}

	workdir := setupWorkdir(md, repo)
	defer removeWorkdir(workdir)

	result := &ResultOutput{Branch: branch}
	authedURL := injectToken(normalizeCloneURLToHTTPS(cloneURL), s.ghToken)

	defaultBranch, head, failResult, err := s.resolveDefaultBranch(ctx, md, authedURL, result)
	if failResult != nil || err != nil {
		return failResult, err
	}
	glog.V(2).Infof(
		"execution: pinned ref=%s (provenance only); default=%s clone base=resolved HEAD=%s",
		ref, defaultBranch, head,
	)

	reroute, err := s.adoptPushedBranch(
		ctx, md, authedURL, workdir, branch, defaultBranch, plan, result,
	)
	if err != nil || reroute != nil {
		return reroute, err
	}

	if err := s.ops.CloneAtRef(ctx, authedURL, head, workdir); err != nil {
		return s.fail(ctx, md, result, git.ClassifyError(err), err)
	}
	if err := s.ops.SwitchNewBranch(ctx, workdir, branch); err != nil {
		return s.fail(ctx, md, result, git.ClassifyError(err), err)
	}

	bulkResult, mode, bulkFailResult, bulkFailErr := s.runBulkUpdate(
		ctx, md, workdir, updateScope, result,
	)
	if bulkFailResult != nil || bulkFailErr != nil {
		return bulkFailResult, bulkFailErr
	}

	report, claudeErr := s.runUpdate(ctx, workdir, plan, bulkResult, updateScope, mode)
	if claudeErr != nil {
		return s.salvageAfterClaudeFailure(
			ctx, md, workdir, branch, defaultBranch, plan, result, claudeErr,
		)
	}

	removedIgnores, failResult, err := s.removeIgnoresAndRunGates(
		ctx, md, workdir, plan, result, report,
	)
	if failResult != nil || err != nil {
		return failResult, err
	}

	return s.commitPushAndOpenPR(
		ctx, md, workdir, branch, defaultBranch, plan, report, result, removedIgnores,
	)
}

// removeIgnoresAndRunGates removes the plan's stale ignore IDs and then runs
// the gate targets (with the single bounded repair) on the cleaned tree. The
// order is the point: the gates must judge the repository as it will ship.
func (s *executionStep) removeIgnoresAndRunGates(
	ctx context.Context,
	md *agentlib.Markdown,
	workdir string,
	plan *PlanOutput,
	result *ResultOutput,
	report *executionReport,
) ([]string, *agentlib.Result, error) {
	removed, failResult, err := s.applyStaleIgnoreRemoval(ctx, md, workdir, plan, result)
	if failResult != nil || err != nil {
		return nil, failResult, err
	}
	if failResult, err := s.gatesWithRepair(
		ctx, md, workdir, plan, result, report,
	); failResult != nil || err != nil {
		return nil, failResult, err
	}
	return removed, nil, nil
}

// applyStaleIgnoreRemoval removes the plan's stale ignore IDs from the three
// ignore surfaces and records the IDs actually deleted. A surface read/write
// failure fails the run; an empty plan changes no file.
func (s *executionStep) applyStaleIgnoreRemoval(
	ctx context.Context,
	md *agentlib.Markdown,
	workdir string,
	plan *PlanOutput,
	result *ResultOutput,
) ([]string, *agentlib.Result, error) {
	removed, err := removeStaleIgnores(ctx, workdir, plan.IgnoreClassifications)
	if err != nil {
		failResult, failErr := s.fail(ctx, md, result, git.ErrorCategoryUnknown, err)
		return nil, failResult, failErr
	}
	if len(removed) > 0 {
		glog.V(2).Infof("execution: removed stale ignore IDs: %v", removed)
		result.RemovedIgnores = removed
	}
	return removed, nil, nil
}

// resolveDefaultBranch resolves the remote's default branch and the SHA at its
// tip before any adoption or clone. The PR base and every origin/<default>
// comparison depend on it, so a repo whose default is `main` opens its PR
// against `main`. Returns the step's failure Result on a resolution error.
func (s *executionStep) resolveDefaultBranch(
	ctx context.Context,
	md *agentlib.Markdown,
	authedURL string,
	result *ResultOutput,
) (defaultBranch, head string, failResult *agentlib.Result, err error) {
	defaultBranch, head, err = s.ops.ResolveDefaultBranch(ctx, authedURL)
	if err != nil {
		failResult, err = s.fail(
			ctx, md, result, git.ClassifyError(err),
			errors.Wrap(ctx, err, "resolve current default branch"),
		)
		return "", "", failResult, err
	}
	return defaultBranch, head, nil, nil
}

// salvageAfterClaudeFailure decides what to do when the Claude sub-call
// errored (timeout, permission refusal, CLI crash). It does NOT trust the
// model's own verdict, because the model does not have one — it failed. It
// asks the gates instead.
//
// Rationale: the gate targets are the deterministic verdict and the model's
// self-report never was. A run on 2026-08-16 reached gate_exit: 0 and was
// still discarded because the model died afterwards; the update was complete
// and green, and nothing was pushed. When the gates pass, the work on disk is
// good regardless of how the model exited.
//
// The pull request opens at the deployment's configured PR_TARGET, like every
// other path. The model's one non-gated duty, the CHANGELOG bullet, is not
// left to the model: commitPushAndOpenPR runs EnsureChangelog before the
// commit, so salvaged work carries its CHANGELOG entry too. Forcing draft here
// stranded the PR instead — the PR watcher skips drafts, and ai_review fails a
// draft against PR_TARGET=ready as a draft-ness mismatch, so nothing ever
// marked it ready.
//
// Gates red means no salvage: fail with the Claude error, which is the more
// actionable cause.
func (s *executionStep) salvageAfterClaudeFailure(
	ctx context.Context,
	md *agentlib.Markdown,
	workdir, branch, defaultBranch string,
	plan *PlanOutput,
	result *ResultOutput,
	claudeErr error,
) (*agentlib.Result, error) {
	// Classify rather than hardcoding unknown: a permission refusal and a
	// genuine model failure need different operator responses, and recording
	// both as "unknown" is what made the 2026-08-16 incident read as a
	// deadline problem instead of an allowlist one.
	category := git.ClassifyError(claudeErr)
	glog.Warningf(
		"execution: claude sub-call failed (category=%s) — re-running gates to "+
			"decide whether the work on disk is salvageable: %v",
		category, claudeErr,
	)

	// The model produced no parseable report, so PR body metadata (deps
	// counted, vulns fixed) is empty rather than guessed at.
	report := &executionReport{}
	// Remove the plan's stale ignores even on the salvage path: the removal is
	// independent of the Claude sub-call, and the gate run that decides the
	// salvage must judge the cleaned repository.
	removedIgnores, failResult, err := s.applyStaleIgnoreRemoval(ctx, md, workdir, plan, result)
	if failResult != nil || err != nil {
		return failResult, err
	}
	if failResult, err := s.rerunGates(ctx, md, workdir, plan, result, report); err != nil {
		return failResult, err
	} else if failResult != nil {
		// rerunGates already wrote a ## Result with its own category; re-write
		// it so the recorded cause is the Claude failure that started this,
		// not the gate breakage that followed from it.
		return s.fail(ctx, md, result, category, claudeErr)
	}

	glog.Warningf(
		"execution: gates green despite claude failure — salvaging as a pull "+
			"request (branch=%s, target=%s)", branch, s.prTarget,
	)
	return s.commitPushAndOpenPR(
		ctx, md, workdir, branch, defaultBranch, plan, report, result, removedIgnores,
	)
}

// replayGuard re-routes when a prior run already produced a successful
// ## Result — the PR exists; redoing clone/push would duplicate work.
// A failed ## Result does NOT re-route: the phase is the resume cursor and
// a retry re-runs the pipeline.
func (s *executionStep) replayGuard(
	ctx context.Context,
	md *agentlib.Markdown,
) *agentlib.Result {
	prior, err := agentlib.ExtractSection[ResultOutput](ctx, md, "## Result")
	if err != nil || prior == nil {
		return nil
	}
	if prior.Outcome != ResultOutcomeOpened && prior.Outcome != ResultOutcomeAdopted {
		return nil
	}
	glog.V(2).Infof(
		"execution: replay guard — ## Result already %s (pr=%s), re-routing to ai_review",
		prior.Outcome, prior.PRURL,
	)
	return &agentlib.Result{
		Status:    agentlib.AgentStatusDone,
		NextPhase: domain.TaskPhaseAIReview.String(),
	}
}

// adoptExistingPR is the crash-window guard: the branch name is
// deterministic, so if an open PR for it already exists (a prior run pushed
// + created the PR but crashed before ## Result landed), adopt it instead of
// re-pushing. Errors are logged and ignored — the subsequent push would
// surface a real problem loudly.
func (s *executionStep) adoptExistingPR(
	ctx context.Context,
	md *agentlib.Markdown,
	repo, branch string,
) *agentlib.Result {
	url, err := s.gh.FindOpenPRByHead(ctx, repo, branch)
	if err != nil {
		glog.Warningf("execution: pr-adopt lookup failed (continuing): %v", err)
		return nil
	}
	if url == "" {
		return nil
	}
	glog.V(2).Infof("execution: adopting existing PR %s for branch %s", url, branch)
	output := ResultOutput{
		Outcome: ResultOutcomeAdopted,
		Branch:  branch,
		PRURL:   url,
	}
	section, err := agentlib.MarshalSectionTyped(ctx, "## Result", output)
	if err != nil {
		glog.Warningf("execution: marshal adopted ## Result failed: %v", err)
		return nil
	}
	md.ReplaceSection(section)
	return &agentlib.Result{
		Status:    agentlib.AgentStatusDone,
		NextPhase: domain.TaskPhaseAIReview.String(),
	}
}

// adoptPushedBranch is the pushed-branch crash-window guard. It looks up the
// deterministic branch on the remote and, when it exists, delegates to
// openPRFromPushedBranch. A lookup error logs and falls through to the normal
// path, which surfaces real problems loudly.
func (s *executionStep) adoptPushedBranch(
	ctx context.Context,
	md *agentlib.Markdown,
	authedURL, workdir, branch, defaultBranch string,
	plan *PlanOutput,
	result *ResultOutput,
) (*agentlib.Result, error) {
	pushedSHA, err := s.ops.RemoteBranchSHA(ctx, authedURL, branch)
	if err != nil {
		glog.Warningf(
			"execution: remote-branch lookup failed (continuing): %s",
			git.RedactToken(err.Error()),
		)
		return nil, nil
	}
	if pushedSHA == "" {
		return nil, nil
	}
	glog.V(2).Infof(
		"execution: branch %s already pushed at %s with no open PR — opening PR from it",
		branch, pushedSHA,
	)
	return s.openPRFromPushedBranch(
		ctx, md, authedURL, workdir, branch, defaultBranch, plan, result,
	)
}

// openPRFromPushedBranch is the second crash-window guard: the deterministic
// branch fix/update-go-<ref:7> is already on the remote but no open PR exists.
// A prior run pushed it and died before `gh pr create`, so a re-run would
// commit again (Commit pins no dates, so the SHA changes) and its non-force
// push would be rejected as non-fast-forward on every retry until the trigger
// cap — with no PR ever opened. The pushed head already passed the gates
// before it was pushed (the normal and salvage paths both push only after
// green gates), so opening the PR from it is safe.
//
// This path NEVER pushes, commits, or runs the update/gates: it only clones
// the pushed branch and opens the PR.
//
// The PR opens at s.prTarget, the deployment's configured target — the same
// target the normal and salvage paths use, so a branch adopted after a crash
// opens exactly as its first run would have. ai_review keeps its draft-ness
// check.
func (s *executionStep) openPRFromPushedBranch(
	ctx context.Context,
	md *agentlib.Markdown,
	authedURL, workdir, branch, defaultBranch string,
	plan *PlanOutput,
	result *ResultOutput,
) (*agentlib.Result, error) {
	// ref = branch name; checkout DWIM resolves it against origin.
	if err := s.ops.CloneAtRef(ctx, authedURL, branch, workdir); err != nil {
		return s.fail(ctx, md, result, git.ClassifyError(err), err)
	}

	taskID, err := resolveTaskIdentifier(ctx, md)
	if err != nil {
		return s.fail(ctx, md, result, git.ErrorCategoryMissingTaskIdentifier, err)
	}
	baseGoMod, _ := s.ops.ShowFile(ctx, workdir, "origin/"+defaultBranch, "go.mod")
	subject, _, err := s.commitSubjectFor(ctx, workdir, defaultBranch, baseGoMod)
	if err != nil {
		return s.fail(ctx, md, result, git.ErrorCategoryUnknown, err)
	}
	prURL, err := s.gh.CreatePR(
		ctx, workdir, defaultBranch, branch, subject,
		buildPRBody(taskID, plan, &executionReport{}, nil, nil),
		s.prTarget,
		s.autoMergeLabel,
	)
	if err != nil {
		return s.fail(ctx, md, result, git.ErrorCategoryUnknown, err)
	}

	result.Outcome = ResultOutcomeOpened
	result.PRURL = prURL
	section, err := agentlib.MarshalSectionTyped(ctx, "## Result", *result)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "marshal ## Result section")
	}
	md.ReplaceSection(section)

	glog.V(2).Infof(
		"execution: opened %s PR %s from already-pushed branch %s",
		s.prTarget, prURL, branch,
	)
	return &agentlib.Result{
		Status:    agentlib.AgentStatusDone,
		NextPhase: domain.TaskPhaseAIReview.String(),
	}, nil
}

// validatePlan extracts and validates the ## Plan section. The readiness check
// mirrors planning's shouldClose: it runs off hasWorkForScope(scope), never off
// the model's outcome/HasWork labels. A label check here is the same bug as the
// planning `||` — on 2026-08-19 bborbe/log (update_scope=deps) carried
// outcome=no_update_needed + has_work=false while dep_updates_expected=true;
// v0.9.3 fixed planning to route it to execution, and this guard re-rejected
// it by trusting the model's boolean. The plan in markdown is already
// scope-filtered by planning's appliesScope, so hasWorkForScope on it is
// consistent with the decision that routed here.
func (s *executionStep) validatePlan(
	ctx context.Context,
	md *agentlib.Markdown,
	updateScope UpdateScope,
) (*PlanOutput, error) {
	plan, err := agentlib.ExtractSection[PlanOutput](ctx, md, "## Plan")
	if err != nil || plan == nil {
		return nil, errors.Wrapf(ctx, err, "execution invoked but planning did not complete")
	}
	if !plan.hasWorkForScope(updateScope) {
		return nil, errors.Errorf(
			ctx,
			"execution invoked but plan shows no in-scope work for scope=%s: "+
				"dep_updates_expected=%t vulns=%d go_bump=%t",
			updateScope, plan.DepUpdatesExpected, len(plan.Vulns), plan.GoBump != nil,
		)
	}
	if len(plan.GateTargets) == 0 {
		return nil, errors.Errorf(ctx, "execution invoked with empty gate_targets")
	}
	return plan, nil
}

// extractFrontmatter reads the required frontmatter fields.
func (s *executionStep) extractFrontmatter(
	ctx context.Context,
	md *agentlib.Markdown,
) (repo, cloneURL, ref string, _ error) {
	repo, _ = md.Frontmatter.String("repo")
	cloneURL, _ = md.Frontmatter.String("clone_url")
	ref, _ = md.Frontmatter.String("ref")
	if repo == "" || cloneURL == "" || ref == "" {
		return "", "", "", errors.Errorf(
			ctx,
			"missing frontmatter: repo=%q clone_url=%q ref=%q",
			repo, cloneURL, ref,
		)
	}
	if len(ref) < 7 {
		return "", "", "", errors.Errorf(ctx, "frontmatter ref too short for branch name: %q", ref)
	}
	return repo, cloneURL, ref, nil
}

// bulkUpdateSection renders the deterministic bulk-update outcome for the
// prompt. Fail-closed: when the sequence did not run, the model is told so
// explicitly and instructed to run it itself in the foreground, rather than
// being left to assume the deps are current. Two deliberate exceptions render
// SKIPPED instead — the golang-only scope, which excludes module dependencies
// entirely, and an advisory-driven task, where the sweep would overshoot the
// advisory's fixed_version. In both the update is skipped by design, not
// failed, and the model must not run it either.
func bulkUpdateSection(bulk BulkUpdateResult, scope UpdateScope, mode bulkMode) string {
	if mode.advisoryDriven {
		return "## Bulk update — SKIPPED\n\n" +
			"This task carries an `advisory` block, so the deterministic bulk " +
			"dependency update (`go get -u ./...` + `go mod tidy`) was deliberately " +
			"NOT run: sweeping every module to @latest overshoots the advisory's " +
			"`fixed_version`, which is the one bump this task exists to make. The " +
			"targeted fix in update-sequence step 4 is the WHOLE bump — do NOT run " +
			"`go get -u ./...`, do NOT run `go mod tidy -u`, and do not update any " +
			"module the plan's `vulns` list does not name. Keep the go.mod diff " +
			"readable as \"this advisory is fixed\"."
	}
	if scope.IsGolangOnly() {
		return "## Bulk update — SKIPPED\n\n" +
			"The update_scope is `golang`, so the deterministic bulk dependency " +
			"update (`go get -u ./...` + `go mod tidy`) was deliberately NOT run. " +
			"Do NOT run it and do not update module dependencies in this phase."
	}
	if mode.vulnScoped() {
		return "## Bulk update — SKIPPED\n\n" +
			"This is a vuln-scoped task: its `vulns` list names " +
			strings.Join(mode.vulnIDs, ", ") + ". The deterministic bulk dependency " +
			"update (`go get -u ./...` + `go mod tidy`) was deliberately NOT run: " +
			"sweeping every module to @latest is a superset of every listed " +
			"`fixed_version`, so it would carry unrelated bumps and destroy the " +
			"\"these advisories are fixed\" reading of the diff. The targeted " +
			"`go get <pkg>@<fixed>` bumps in update-sequence step 4 are the WHOLE " +
			"change — never widen: do NOT run `go get -u ./...`, do NOT run " +
			"`go mod tidy -u`, and do not update any module outside the plan's " +
			"fix-action findings. If a targeted bump does not clear a finding, stop " +
			"and report the red gate target; never fall back to a full update."
	}
	if bulk.Ran {
		return "## Bulk update — ALREADY DONE\n\n" +
			"`go get -u ./...` and `go mod tidy` have ALREADY been run for you in " +
			"this workdir. **Skip update-sequence step 3.** Do not re-run them and " +
			"do not background anything. Output:\n\n```\n" + bulk.Output + "\n```"
	}
	return "## Bulk update — DID NOT RUN\n\n" +
		"The deterministic bulk update FAILED, so the dependency graph is NOT " +
		"updated: " + bulk.FailDetail + "\n\nRun update-sequence step 3 yourself, " +
		"in the FOREGROUND. Output so far:\n\n```\n" + bulk.Output + "\n```"
}

// runBulkUpdate decides whether the deterministic `go get -u ./...` sweep may
// run, and runs it. It returns the result the prompt section renders, whether
// the task is advisory-driven, and a non-nil failResult when the run must
// stop.
//
// An externally-supplied advisory changes what the sweep may do. `go get -u
// ./...` takes every module to @latest, a superset of the advisory's
// fixed_version whenever a newer release exists — so the targeted
// `go get <pkg>@<fixed>` that follows is a no-op or a downgrade, and the PR
// diff can no longer be read as "this advisory is fixed". Observed
// 2026-09-18: x/text v0.3.0 → v0.42.0 while the plan named v0.3.7/v0.3.8. On
// an advisory-driven task the targeted pin is the whole bump, so the sweep is
// skipped. Planning already validated the block (a malformed one escalates
// needs_input before execution), so a parse error here is unexpected and fails
// the run rather than silently sweeping.
//
// Running the sweep in Go at all (rather than letting the model do it) is what
// stops the model backgrounding a long `go get` and then blocking on
// TaskOutput until the Job deadline kills it (see BulkUpdater). golang-only
// scope skips the dep update — the model is told the bulk update is out of
// scope via the prompt section instead of running it.
func (s *executionStep) runBulkUpdate(
	ctx context.Context,
	md *agentlib.Markdown,
	workdir string,
	updateScope UpdateScope,
	result *ResultOutput,
) (BulkUpdateResult, bulkMode, *agentlib.Result, error) {
	advisory, err := parseAdvisoryBlock(ctx, md)
	if err != nil {
		failResult, failErr := s.fail(ctx, md, result, git.ErrorCategoryUnknown,
			errors.Wrap(ctx, err, "invalid advisory block at execution"))
		return BulkUpdateResult{}, bulkMode{}, failResult, failErr
	}
	if advisory != nil {
		return BulkUpdateResult{FailDetail: bulkSkippedAdvisoryDetail},
			bulkMode{advisoryDriven: true}, nil, nil
	}
	// A malformed `vulns` list is never treated as absent: absent means the
	// full sweep, which is the behaviour a vuln task exists to remove. Parse it
	// before any short-circuit so a typo always fails closed.
	vulnIDs, err := parseVulnsList(ctx, md)
	if err != nil {
		failResult, failErr := s.fail(ctx, md, result, git.ErrorCategoryUnknown,
			errors.Wrap(ctx, err, "invalid vulns frontmatter at execution"))
		return BulkUpdateResult{}, bulkMode{}, failResult, failErr
	}
	if updateScope.IsGolangOnly() {
		return BulkUpdateResult{FailDetail: bulkSkippedGolangDetail}, bulkMode{}, nil, nil
	}
	if len(vulnIDs) > 0 {
		return BulkUpdateResult{FailDetail: bulkSkippedVulnDetail},
			bulkMode{vulnIDs: vulnIDs}, nil, nil
	}
	bulkResult, bulkErr := s.bulk.Run(ctx, workdir)
	if bulkErr != nil {
		failResult, failErr := s.fail(ctx, md, result, git.ErrorCategoryUnknown, bulkErr)
		return BulkUpdateResult{}, bulkMode{}, failResult, failErr
	}
	return bulkResult, bulkMode{}, nil, nil
}

// runUpdate issues the workdir-scoped Claude sub-call (targeted vuln fixes +
// repair-to-green + CHANGELOG bullet). The bulk dependency update already ran
// deterministically in Go before this call. The sub-call has NO git and NO gh
// tools — its tool scope is file-edit + go/make only.
func (s *executionStep) runUpdate(
	ctx context.Context,
	workdir string,
	plan *PlanOutput,
	bulk BulkUpdateResult,
	updateScope UpdateScope,
	mode bulkMode,
) (*executionReport, error) {
	planJSON, err := agentlib.MarshalSectionTyped(ctx, "## Plan", *plan)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "marshal plan for prompt")
	}
	prompt := prompts.ExecutionPrompt() +
		"\n\n## Workdir\n\n" + workdir +
		"\n\n## Target Go\n\n" + resolveTargetGo(ctx, workdir) +
		"\n\n" + updateScopeSection(updateScope) +
		"\n\n" + bulkUpdateSection(bulk, updateScope, mode) +
		"\n\n" + planJSON.Heading + "\n\n" + planJSON.Body
	runCtx, cancel := context.WithTimeout(ctx, claudeExecutionTimeout)
	defer cancel()
	runResult, err := s.runner.Run(runCtx, prompt)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "claude execution run")
	}
	report, perr := parseJSONResponse[executionReport](ctx, runResult.Result)
	if perr != nil {
		// Best-effort metadata — the deterministic gate re-run below is the
		// actual verdict; do not fail the pipeline over report formatting.
		glog.Warningf("execution: parse claude report failed (continuing): %v", perr)
		return &executionReport{}, nil
	}
	return report, nil
}

// rerunGates re-runs every planned gate target deterministically. Returns a
// non-nil failResult when a target stays red (design: Status Failed with the
// failing target + output tail in Message; resume cursor = execution).
func (s *executionStep) rerunGates(
	ctx context.Context,
	md *agentlib.Markdown,
	workdir string,
	plan *PlanOutput,
	result *ResultOutput,
	report *executionReport,
) (*agentlib.Result, error) {
	target, tail, exitCode, err := s.firstRedTarget(ctx, workdir, plan)
	if err != nil {
		return nil, err
	}
	if target != "" {
		return s.failRedTarget(ctx, md, result, report, target, tail, exitCode)
	}
	result.GateExit = 0
	return nil, nil
}

// firstRedTarget runs the planned gate targets in order and returns the first
// one that is red. It returns target == "" when every target is green. The
// ctx.Done() check between targets is load-bearing: each target is a `make`
// subprocess that can run for minutes, so a cancelled context must not walk
// the rest of the list.
func (s *executionStep) firstRedTarget(
	ctx context.Context,
	workdir string,
	plan *PlanOutput,
) (target, tail string, exitCode int, err error) {
	for _, t := range plan.GateTargets {
		select {
		case <-ctx.Done():
			return "", "", 0, errors.Wrap(ctx, ctx.Err(), "gate re-run cancelled")
		default:
		}
		tail, exitCode, err := s.gate.RunTarget(ctx, workdir, t)
		if err != nil {
			return t, tail, exitCode, nil
		}
	}
	return "", "", 0, nil
}

// failRedTarget writes the Failed ## Result for a red gate target — the shared
// shape of the plain re-run, the post-repair re-run, and the repair-skipped
// path.
func (s *executionStep) failRedTarget(
	ctx context.Context,
	md *agentlib.Markdown,
	result *ResultOutput,
	report *executionReport,
	target, tail string,
	exitCode int,
) (*agentlib.Result, error) {
	result.GateExit = exitCode
	result.FailedTarget = target
	msg := fmt.Sprintf("gate target %q failed (exit %d): %s", target, exitCode, tail)
	if report.Blocked != "" {
		msg += " — claude reported blocked: " + report.Blocked
	}
	return s.fail(ctx, md, result, git.ErrorCategoryUnknown, errors.Errorf(ctx, "%s", msg))
}

// gatesWithRepair is the normal-path gate cycle: run the plan's targets, and
// when one is red give the model exactly ONE bounded repair attempt, then run
// every target again. The second run is the verdict — a repair sub-call error
// or an unparseable reply only logs and never short-circuits it.
//
// The repair is skipped when the Job budget cannot cover it plus the second
// gate run and the commit/push tail; the run then fails exactly as a plain
// red gate does.
func (s *executionStep) gatesWithRepair(
	ctx context.Context,
	md *agentlib.Markdown,
	workdir string,
	plan *PlanOutput,
	result *ResultOutput,
	report *executionReport,
) (*agentlib.Result, error) {
	target, tail, exitCode, err := s.firstRedTarget(ctx, workdir, plan)
	if err != nil {
		return nil, err
	}
	if target == "" {
		result.GateExit = 0
		return nil, nil
	}

	if !hasGateRepairBudget(ctx) {
		glog.Warningf("execution: skipping gate repair — insufficient job budget")
		return s.failRedTarget(ctx, md, result, report, target, tail, exitCode)
	}

	glog.V(2).Infof("execution: gate %q red — running repair sub-call", target)
	repairErr := s.runGateRepair(ctx, workdir, target, tail)
	if repairErr != nil {
		glog.Warningf(
			"execution: gate repair sub-call failed (continuing to gate re-run): %v",
			repairErr,
		)
	} else {
		glog.V(2).Infof("execution: gate repair sub-call completed for %q", target)
	}

	return s.rerunGates(ctx, md, workdir, plan, result, report)
}

// hasGateRepairBudget reports whether the Job has enough budget left for the
// repair plus the second gate run and the commit/push tail. A context without
// a deadline is treated as unlimited.
func hasGateRepairBudget(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	if !ok {
		return true
	}
	return time.Until(deadline) >= gateRepairTimeout+5*time.Minute
}

// runGateRepair issues the single bounded gate-repair Claude sub-call. The
// reply is parsed best-effort: an unparseable reply is a warning, not a
// failure, because the second gate run decides the outcome.
func (s *executionStep) runGateRepair(
	ctx context.Context,
	workdir, target, tail string,
) error {
	prompt := prompts.GateRepairPrompt() +
		"\n\n## Workdir\n\n" + workdir +
		"\n\n## Failing gate target\n\n" + target +
		"\n\n## Gate output\n\n```\n" + tail + "\n```"
	runCtx, cancel := context.WithTimeout(ctx, gateRepairTimeout)
	defer cancel()
	runResult, err := s.runner.Run(runCtx, prompt)
	if err != nil {
		return errors.Wrap(ctx, err, "claude gate repair run")
	}
	if _, perr := parseJSONResponse[gateRepairReport](ctx, runResult.Result); perr != nil {
		glog.Warningf("execution: parse gate repair report failed (continuing): %v", perr)
	}
	return nil
}

// commitPushAndOpenPR runs the no-effective-change guard, then the guarded
// commit → push → PR tail, and writes the successful ## Result. The PR opens
// at s.prTarget on every path — normal, salvage and adopt — so ai_review's
// draft-ness check always compares against what was actually requested.
func (s *executionStep) commitPushAndOpenPR(
	ctx context.Context,
	md *agentlib.Markdown,
	workdir, branch, defaultBranch string,
	plan *PlanOutput,
	report *executionReport,
	result *ResultOutput,
	removedIgnores []string,
) (*agentlib.Result, error) {
	changed, err := s.ops.ChangedFiles(ctx, workdir)
	if err != nil {
		return s.fail(ctx, md, result, git.ErrorCategoryUnknown, err)
	}
	if isNoEffectiveChange(changed) {
		return s.noEffectiveChange(ctx, md, plan, changed)
	}
	changed, err = s.filterWorkflowRegen(ctx, workdir, defaultBranch, changed)
	if err != nil {
		return s.fail(ctx, md, result, git.ErrorCategoryUnexpectedDiff, err)
	}

	baseGoMod, _ := s.ops.ShowFile(ctx, workdir, "origin/"+defaultBranch, "go.mod")
	subject, fromCommits, err := s.commitSubjectFor(ctx, workdir, defaultBranch, baseGoMod)
	if err != nil {
		return s.fail(ctx, md, result, git.ErrorCategoryUnknown, err)
	}

	changed, err = s.ensureHandWrittenChangelog(
		ctx, workdir, baseGoMod, fromCommits, changed,
	)
	if err != nil {
		return s.fail(ctx, md, result, git.ErrorCategoryUnknown, err)
	}

	if _, err := s.ops.Commit(ctx, workdir, subject, changed...); err != nil {
		return s.fail(ctx, md, result, git.ClassifyError(err), err)
	}

	// Post-commit guard (belt + suspenders): the release trust model depends
	// on the commit containing only the guarded change set. Mirrors the
	// pre-commit classification: legitimately-regenerated workflow files (the
	// update's own doing, committed above) are allowed; a no-op regeneration
	// or an unrelated edit in the commit is still refused.
	committed, err := s.ops.CommittedFiles(ctx, workdir)
	if err != nil {
		return s.fail(ctx, md, result, git.ErrorCategoryUnknown, err)
	}
	if err := s.verifyCommittedWorkflows(ctx, workdir, defaultBranch, committed); err != nil {
		return s.fail(ctx, md, result, git.ErrorCategoryUnexpectedDiff, err)
	}

	if err := s.ops.Push(ctx, workdir, branch); err != nil {
		return s.fail(ctx, md, result, git.ClassifyError(err), err)
	}

	vulnsFixed := intersectFixVulns(plan, report)
	taskID, err := resolveTaskIdentifier(ctx, md)
	if err != nil {
		return s.fail(ctx, md, result, git.ErrorCategoryMissingTaskIdentifier, err)
	}
	prURL, err := s.gh.CreatePR(
		ctx, workdir, defaultBranch, branch, subject,
		buildPRBody(taskID, plan, report, vulnsFixed, removedIgnores),
		s.prTarget,
		s.autoMergeLabel,
	)
	if err != nil {
		return s.fail(ctx, md, result, git.ErrorCategoryUnknown, err)
	}

	result.Outcome = ResultOutcomeOpened
	result.PRURL = prURL
	result.DepsUpdated = report.DepsUpdated
	result.VulnsFixed = vulnsFixed
	section, err := agentlib.MarshalSectionTyped(ctx, "## Result", *result)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "marshal ## Result section")
	}
	md.ReplaceSection(section)

	glog.V(2).Infof("execution: PR opened (target=%s) %s branch=%s", s.prTarget, prURL, branch)
	return &agentlib.Result{
		Status:    agentlib.AgentStatusDone,
		NextPhase: domain.TaskPhaseAIReview.String(),
	}, nil
}

// ensureHandWrittenChangelog runs the deterministic CHANGELOG writer on the
// hand-written path (Defects 2/3/5) and re-fetches the changed set so the
// commit pathspec and the post-commit guard see any CHANGELOG.md the writer
// created or modified: canonical preamble on fresh files, the unreleased
// section after the preamble, and a `chore:` bullet naming the actual bumps. A
// from-commits target skips the writer — its entry is the conventional commit
// subject and the PR touches no CHANGELOG.md.
func (s *executionStep) ensureHandWrittenChangelog(
	ctx context.Context,
	workdir string,
	baseGoMod []byte,
	fromCommits bool,
	changed []string,
) ([]string, error) {
	if fromCommits {
		// The from-commits entry is the commit subject: the PR must not carry
		// a CHANGELOG.md edit, so a stray model edit stays out of the commit.
		if containsPath(changed, changelogFileName) {
			glog.Warningf(
				"execution: from-commits target — dropping CHANGELOG.md from the commit pathspec",
			)
			return dropPaths(changed, []string{changelogFileName}), nil
		}
		return changed, nil
	}
	if _, err := os.Stat(workdir); err != nil {
		return changed, nil
	}
	if _, err := EnsureChangelog(ctx, workdir, baseGoMod); err != nil {
		return nil, err
	}
	return s.ops.ChangedFiles(ctx, workdir)
}

// containsPath reports whether paths carries target.
func containsPath(paths []string, target string) bool {
	for _, p := range paths {
		if p == target {
			return true
		}
	}
	return false
}

// commitSubjectFor returns the commit subject (also the PR title) for the
// bump commit and whether the target repo is on the from-commits changelog
// path. On a from-commits target (`.maintainer.yaml` declares
// `changelog: from-commits` and CHANGELOG.md carries no unreleased heading —
// the same gate github-releaser-agent applies) it is a conventional subject
// naming the modules actually bumped, and the CHANGELOG.md writer is skipped;
// on every other target it stays prTitle and EnsureChangelog runs.
func (s *executionStep) commitSubjectFor(
	ctx context.Context,
	workdir, defaultBranch string,
	baseGoMod []byte,
) (subject string, fromCommits bool, err error) {
	cfgBytes, cfgErr := s.ops.ShowFile(
		ctx, workdir, "origin/"+defaultBranch, maintainerConfigFileName,
	)
	if cfgErr != nil {
		glog.V(2).Infof(
			"execution: read %s failed (hand-written changelog path): %v",
			maintainerConfigFileName, cfgErr,
		)
	}
	changelog, changelogErr := os.ReadFile(
		filepath.Join(workdir, changelogFileName),
	) // #nosec G304 -- workdir is os.TempDir-rooted; filename is a constant
	if changelogErr != nil && !os.IsNotExist(changelogErr) {
		glog.V(2).Infof("execution: read CHANGELOG.md failed: %v", changelogErr)
	}
	if !FromCommitsChangelog(ctx, cfgBytes, changelog) {
		return prTitle, false, nil
	}
	subj, err := CommitSubject(ctx, workdir, baseGoMod)
	if err != nil {
		return "", false, errors.Wrap(ctx, err, "build from-commits commit subject")
	}
	return subj, true, nil
}

// noEffectiveChange writes ## Result(outcome=no_update_needed) and routes to
// done — the same terminal-success shape planning's own no-op path uses
// (design guard for the go-skeleton PR #51 incident: planning's go-list scan
// can classify has_work=true on stale INDIRECT deps that go get -u ./... +
// go mod tidy no-op under MVS resolution; the only diff left in that run was
// the CHANGELOG bullet Claude wrote describing dependency updates that don't
// exist). Nothing is committed, pushed, or opened as a PR — the workdir
// (and any CHANGELOG-only edit in it) is simply discarded by the caller's
// deferred cleanup.
//
// A no-change verdict is only a success when this image could have made the
// change: when the plan asked for a go bump above the toolchain baked into this
// image, the empty diff is the run's inability, not the repo's currency, and it
// ends Failed/human_review with both versions named (the same guard planning
// applies to its own no-work terminal).
func (s *executionStep) noEffectiveChange(
	ctx context.Context,
	md *agentlib.Markdown,
	plan *PlanOutput,
	changed []string,
) (*agentlib.Result, error) {
	if plan != nil && plan.GoBump != nil && toolchainBelowTarget(plan.GoBump.To) {
		glog.Warningf(
			"execution: no effective change but image toolchain %s is below the planned go bump %s — failing instead of completing",
			targetGoVersion(),
			plan.GoBump.To,
		)
		return failUnreachableTarget(
			ctx, md, plan.GoBump.From, targetGoVersion(), plan.GoBump.To,
		), nil
	}
	glog.V(2).Infof(
		"execution: no effective change after claude sub-call (changed=%v) — discarding workdir",
		changed,
	)
	output := ResultOutput{Outcome: ResultOutcomeNoUpdateNeeded}
	section, err := agentlib.MarshalSectionTyped(ctx, "## Result", output)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "marshal ## Result section (no_update_needed)")
	}
	md.ReplaceSection(section)
	return &agentlib.Result{
		Status:    agentlib.AgentStatusDone,
		NextPhase: domain.TaskPhaseDone.String(),
	}, nil
}

// fail writes a ## Result(outcome=failed) section with the supplied
// error_category + redacted error string, and returns Status=Failed for
// controller retry (resume cursor = execution; the step never writes
// ## Failure, never mutates assignee/status, never routes human_review).
func (s *executionStep) fail(
	ctx context.Context,
	md *agentlib.Markdown,
	result *ResultOutput,
	category git.ErrorCategory,
	cause error,
) (*agentlib.Result, error) {
	msg := ""
	if cause != nil {
		msg = git.RedactToken(cause.Error())
	}
	output := *result
	output.Outcome = ResultOutcomeFailed
	output.ErrorCategory = category
	output.Error = msg
	section, err := agentlib.MarshalSectionTyped(ctx, "## Result", output)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "marshal ## Result section (failed)")
	}
	md.ReplaceSection(section)
	glog.V(2).Infof("execution failed: category=%s err=%s", category, msg)
	// "execution: " labels the step; the cause already carries the specific
	// detail (e.g. `gate target "check" failed (exit 2): …`), so it is not
	// repeated here.
	return &agentlib.Result{
		Status:  agentlib.AgentStatusFailed,
		Message: "execution: " + msg,
	}, nil
}

// isNoEffectiveChange reports whether changed is empty or a subset of
// {CHANGELOG.md} — i.e. go get -u ./... + go mod tidy produced nothing under
// MVS resolution and the only diff left is the CHANGELOG bullet the Claude
// sub-call writes to describe the (nonexistent) update. This is the
// go-skeleton PR #51 guard: a plan that classified has_work=true off
// go-list's INDIRECT-deps view must not turn into a draft PR containing only
// a fabricated CHANGELOG entry.
func isNoEffectiveChange(changed []string) bool {
	for _, p := range changed {
		if p != changelogFileName {
			return false
		}
	}
	return true
}

// workflowPaths returns the paths under .github/workflows/ (forbidden set).
func workflowPaths(paths []string) []string {
	var offending []string
	for _, p := range paths {
		if strings.HasPrefix(p, workflowsPrefix) {
			offending = append(offending, p)
		}
	}
	return offending
}

// classifyWorkflowChanges splits changed `.github/workflows/*` paths into
// legitimate regenerations (the update's own doing — include in the commit)
// and no-op regenerations (byte-identical to base — skip). The model is
// architecturally forbidden from editing workflows (no git/gh tools in its
// tool scope, the execution prompt forbids `.github/workflows/`, and the
// GitHub App lacks the Workflows permission — design D3), so a workflow-file
// content change present at commit time can only be a deterministic
// regeneration side-effect of the update's own tooling (e.g. a maintainer
// dep-bump rewriting `.github/workflows/*`, `.golangci.yml`,
// `.maintainer.yaml`).
//
// A path whose base (origin/<default>) version cannot be read is a brand-new
// workflow file the update could not have regenerated — an unrelated edit,
// reported as an error so the caller keeps the forbidden-path guard.
func (s *executionStep) classifyWorkflowChanges(
	ctx context.Context,
	workdir, defaultBranch string,
	offending []string,
) (legit, noop []string, err error) {
	for _, p := range offending {
		// Each iteration shells out (ShowFile runs a git subprocess) — check
		// ctx.Done() between paths, same shape as rerunGates.
		select {
		case <-ctx.Done():
			return nil, nil, errors.Wrap(ctx, ctx.Err(), "workflow regeneration check cancelled")
		default:
		}
		// #nosec G304 -- p comes from the repo's own git-status changed-files
		// list (agent-controlled, same trust boundary as the `git add -- <paths>`
		// pathspec annotated G204 in os_exec_git_ops.go); workdir is os.TempDir-
		// rooted.
		work, rerr := os.ReadFile(filepath.Join(workdir, p))
		if rerr != nil {
			return nil, nil, errors.Wrap(ctx, rerr, "read working-tree workflow file "+p)
		}
		base, berr := s.ops.ShowFile(ctx, workdir, "origin/"+defaultBranch, p)
		if berr != nil {
			return nil, nil, errors.Wrap(ctx, berr, "read base workflow file "+p)
		}
		if bytes.Equal(work, base) {
			noop = append(noop, p)
		} else {
			legit = append(legit, p)
		}
	}
	return legit, noop, nil
}

// filterWorkflowRegen applies the forbidden-workflow-path guard to the changed
// set and returns the filtered list to commit. The guard is belt+suspenders
// against the model silently rewriting CI (design D3: App lacks Workflows
// permission; the execution prompt forbids `.github/workflows/`). But a
// maintainer dep-bump can legitimately REGENERATE `.github/workflows/*` (and
// `.golangci.yml` / `.maintainer.yaml`) in the working tree as a deterministic
// side-effect of the update's own tooling. Distinguish the two:
//   - legit regeneration (content differs from base) → include in commit
//   - no-op regeneration (byte-identical to base)     → skip
//   - brand-new workflow file (no base version)        → still fail
func (s *executionStep) filterWorkflowRegen(
	ctx context.Context,
	workdir, defaultBranch string,
	changed []string,
) ([]string, error) {
	offending := workflowPaths(changed)
	if len(offending) == 0 {
		return changed, nil
	}
	legit, noop, err := s.classifyWorkflowChanges(ctx, workdir, defaultBranch, offending)
	if err != nil {
		return nil, errors.Errorf(ctx,
			"update touched forbidden workflow paths %v — refusing to commit", offending)
	}
	if len(noop) > 0 {
		glog.V(2).Infof(
			"execution: workflow regeneration no-op, skipping paths=%v", noop)
		changed = dropPaths(changed, noop)
	}
	if len(legit) > 0 {
		glog.V(2).Infof(
			"execution: workflow regeneration legit, committing paths=%v", legit)
	}
	return changed, nil
}

// verifyCommittedWorkflows is the post-commit belt+suspenders guard: the
// committed set must contain no workflow paths other than legitimately-
// regenerated ones (committed by filterWorkflowRegen above). A no-op
// regeneration or an unrelated edit in the commit is refused before push.
func (s *executionStep) verifyCommittedWorkflows(
	ctx context.Context,
	workdir, defaultBranch string,
	committed []string,
) error {
	offending := workflowPaths(committed)
	if len(offending) == 0 {
		return nil
	}
	if _, noop, err := s.classifyWorkflowChanges(
		ctx, workdir, defaultBranch, offending,
	); err != nil || len(noop) > 0 {
		return errors.Errorf(ctx,
			"commit contains forbidden workflow paths %v — refusing to push", offending)
	}
	return nil
}

// dropPaths returns paths with every entry in drop removed, preserving order.
func dropPaths(paths, drop []string) []string {
	dropSet := make(map[string]struct{}, len(drop))
	for _, d := range drop {
		dropSet[d] = struct{}{}
	}
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if _, ok := dropSet[p]; !ok {
			out = append(out, p)
		}
	}
	return out
}

// intersectFixVulns enforces the design § 4.4 invariant
// Result.vulns_fixed ⊆ {v.id | v ∈ Plan.vulns, action=fix}. When the Claude
// report carried IDs, they are filtered against the plan's fix set; when the
// report was empty/unparseable, the plan's full fix set is used — justified
// because the deterministic green gate proves the scanners are clean.
func intersectFixVulns(plan *PlanOutput, report *executionReport) []string {
	fixSet := map[string]struct{}{}
	var planFix []string
	for _, v := range plan.Vulns {
		if v.Action == VulnActionFix {
			fixSet[v.ID] = struct{}{}
			planFix = append(planFix, v.ID)
		}
	}
	if len(report.VulnsFixed) == 0 {
		return planFix
	}
	var out []string
	for _, id := range report.VulnsFixed {
		if _, ok := fixSet[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

// buildPRBody assembles the informative draft-PR body: what changed, the
// green gate evidence, and the release-agent handoff note. No secrets, no
// attribution.
//
// taskID must be a value resolveTaskIdentifier returned — it is emitted
// unconditionally as the `Task: <uuid>` line, which is what binds the PR to its
// task (and what the required task-link check greps for). Never pass "".
func buildPRBody(
	taskID string,
	plan *PlanOutput,
	report *executionReport,
	vulnsFixed, removedIgnores []string,
) string {
	var b strings.Builder
	b.WriteString("Automated Go toolchain + dependency update.\n\n")
	if plan.GoBump != nil {
		fmt.Fprintf(&b, "- go directive: %s -> %s\n", plan.GoBump.From, plan.GoBump.To)
	}
	if report.DepsUpdated > 0 {
		fmt.Fprintf(&b, "- dependencies updated: %d\n", report.DepsUpdated)
	}
	if len(vulnsFixed) > 0 {
		fmt.Fprintf(&b, "- vulnerabilities fixed: %s\n", strings.Join(vulnsFixed, ", "))
	}
	if len(removedIgnores) > 0 {
		fmt.Fprintf(&b, "- stale ignores removed: %s\n", strings.Join(removedIgnores, ", "))
	}
	fmt.Fprintf(&b, "- gate green: %s (exit 0)\n", strings.Join(plan.GateTargets, ", "))
	if report.Notes != "" {
		fmt.Fprintf(&b, "- notes: %s\n", report.Notes)
	}
	b.WriteString(
		"\nThe changelog entry is the conventional commit subject on a from-commits " +
			"target (`changelog: from-commits`) and the hand-written bullet elsewhere — " +
			"the release agent versions and tags on merge.\n",
	)
	// Unconditional: the caller passes an id that resolveTaskIdentifier already
	// validated, so there is no empty case to guard. A silent `if taskID != ""`
	// here is exactly what let 32 unbound PRs through — the line vanished and
	// nothing said so.
	fmt.Fprintf(&b, "\nTask: %s\n", taskID)
	return b.String()
}

// requireTaskIdentifier fails the run when the task carries no usable
// task_identifier, returning a non-nil Result the caller returns as-is.
//
// It is called from Run BEFORE any clone/update/gate work, and that placement
// is the point: the id comes from frontmatter, so it is knowable in
// milliseconds, and checking here means an unusable id costs seconds instead of
// ~20 minutes of work that can only end in an unbound PR. A late check would
// still be correct but would burn a Job budget and a retry slot on every
// affected task, which is how a fail-closed guard turns into a fleet stall.
func (s *executionStep) requireTaskIdentifier(
	ctx context.Context,
	md *agentlib.Markdown,
) (*agentlib.Result, error) {
	if _, err := resolveTaskIdentifier(ctx, md); err != nil {
		return s.fail(ctx, md, &ResultOutput{}, git.ErrorCategoryMissingTaskIdentifier, err)
	}
	return nil, nil
}

// removeWorkdir discards the run's clone directory. Best-effort by design: a
// cleanup failure must never change the run's verdict.
func removeWorkdir(workdir string) {
	if err := os.RemoveAll(workdir); err != nil {
		glog.Warningf("execution: workdir cleanup failed: path=%s err=%v", workdir, err)
	}
}

// taskIdentifierField is the frontmatter key carrying the vault task UUID.
const taskIdentifierField = "task_identifier"

// resolveTaskIdentifier returns the canonical task UUID from the task
// frontmatter, and an error when there is no usable one.
//
// It replaces a bare `.(string)` assertion that returned "" for every
// non-string and absent value, which made a missing id indistinguishable from
// a present one — the PR body then silently dropped its `Task:` line and the PR
// opened unbound. That fail-open produced 32 unbound PRs from this one fleet
// (measured 2026-12-04), so the contract is now fail-closed: no usable id, no
// PR.
//
// The error names what it actually saw — absent, wrong type, empty, or
// malformed — plus the frontmatter keys present. That is deliberate: an empty
// read has two very different causes (the document the agent received lacked
// the field, which is an upstream defect, vs the value being unreadable here),
// and the message is what routes the next occurrence to the right repo instead
// of leaving it a mystery.
func resolveTaskIdentifier(ctx context.Context, md *agentlib.Markdown) (string, error) {
	if md == nil {
		return "", errors.Errorf(ctx,
			"no task document — cannot read %s, refusing to open an unbound PR",
			taskIdentifierField)
	}
	raw, present := md.Frontmatter[taskIdentifierField]
	if !present {
		return "", errors.Errorf(ctx,
			"%s is absent — refusing to open an unbound PR; frontmatter keys present: %s",
			taskIdentifierField, strings.Join(frontmatterKeys(md), ", "))
	}
	s, ok := raw.(string)
	if !ok {
		return "", errors.Errorf(ctx,
			"%s has type %T, want string — refusing to open an unbound PR; "+
				"frontmatter keys present: %s",
			taskIdentifierField, raw, strings.Join(frontmatterKeys(md), ", "))
	}
	id := strings.TrimSpace(s)
	if id == "" {
		return "", errors.Errorf(ctx,
			"%s is empty — refusing to open an unbound PR", taskIdentifierField)
	}
	// Strictly the canonical 8-4-4-4-12 form, not merely something uuid.Parse
	// accepts: the task-link check greps the body for exactly that shape, and
	// uuid.Parse also takes `urn:uuid:…`, braced and 32-hex-no-hyphen forms —
	// all of which would pass this gate and then fail the check, producing the
	// very unbound PR this function exists to prevent. An upper-case id is
	// accepted and normalised, since only its shape is wrong, not its identity.
	u, err := uuid.Parse(id)
	if err != nil || u.String() != strings.ToLower(id) {
		return "", errors.Errorf(ctx,
			"%s %q is not a canonical UUID (8-4-4-4-12 hex) — the task-link check "+
				"and the binding probe both require one",
			taskIdentifierField, id)
	}
	return u.String(), nil
}

// frontmatterKeys lists the task document's frontmatter keys in sorted order,
// so a failure can name what it did receive without printing any value.
func frontmatterKeys(md *agentlib.Markdown) []string {
	keys := make([]string, 0, len(md.Frontmatter))
	for k := range md.Frontmatter {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
