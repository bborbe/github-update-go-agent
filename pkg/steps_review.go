// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	agentlib "github.com/bborbe/agent"
	"github.com/bborbe/errors"
	domain "github.com/bborbe/vault/pkg/domain"
	"github.com/golang/glog"
	"golang.org/x/mod/semver"

	"github.com/bborbe/github-update-go-agent/pkg/git"
)

// changelogFileName is the changelog the review verifies.
const changelogFileName = "CHANGELOG.md"

// versionHeaderRegexp matches released version headers (## v1.2.3 / ## 1.2.3).
var versionHeaderRegexp = regexp.MustCompile(`(?m)^## v?\d+\.\d+\.\d+`)

// conventionalEntrySubjectRegexp matches the commit-subject changelog filter
// (`feat|fix|perf|revert`, optional scope and breaking mark, colon + space).
// On a from-commits target the commit subject is the changelog entry, so a
// branch whose subjects all fall outside the filter ships no entry.
var conventionalEntrySubjectRegexp = regexp.MustCompile(
	`^(feat|fix|perf|revert)(\([^)]*\))?!?:\s+`,
)

// reviewStep implements agentlib.Step for the ai_review phase — a PURE-GO
// verifier (design D1): every check is derived from independent re-execution
// on a fresh worktree, never copied from ## Result, and a non-LLM verifier
// cannot rubber-stamp. The step carries the configured PRTarget so it can
// compare the observed draft-ness against the configured target rather than
// unconditionally requiring draft.
type reviewStep struct {
	ops      git.GitOps
	gh       GhCli
	gate     GateRunner
	modules  ModuleResolver
	ghToken  string
	prTarget PRTarget
}

// NewReviewStep wires the ai_review verifier with its GitOps seam (fresh
// clone + tag/rev inspection), gh CLI seam (PR state), gate runner
// (independent gate re-run), module-graph resolver (installed version of an
// external advisory's package), the GitHub token, and the configured PRTarget
// the step compares observed draft-ness against. On approval the step writes
// the plain-text ## Your Move operator-action block (PR link + merge action
// + change summary) above ## Plan for the human operator.
func NewReviewStep(
	ops git.GitOps,
	gh GhCli,
	gate GateRunner,
	modules ModuleResolver,
	ghToken string,
	prTarget PRTarget,
) agentlib.Step {
	return &reviewStep{
		ops:      ops,
		gh:       gh,
		gate:     gate,
		modules:  modules,
		ghToken:  ghToken,
		prTarget: prTarget,
	}
}

// Name implements agentlib.Step.
func (s *reviewStep) Name() string { return "github-update-go-review" }

// ShouldRun always returns true — a re-trigger overwrites ## Review.
func (s *reviewStep) ShouldRun(_ context.Context, _ *agentlib.Markdown) (bool, error) {
	return true, nil
}

// Run executes the verification pipeline (design § 4.3 ai_review):
//  1. Read ## Plan + ## Result (fatal error if either missing).
//  2. pr_open + draft matches target — `gh pr view` must report OPEN and the
//     observed draft-ness must match the configured PRTarget.
//  3. Fresh worktree at the branch; re-run every planned gate target → exit 0
//     (gate_green; vulns_clear — the gate wraps the scanners).
//  4. changelog_unreleased — CHANGELOG has an ## Unreleased bullet and no
//     new version header vs master.
//  5. no_new_tag — `git ls-remote --tags` shows no tag at any branch commit.
//  6. All true → ## Review approved + Done/NextPhase human_review (the ONLY
//     writer of that phase; success semantics per doctrine) with the
//     ## Your Move operator-action block — EXCEPT a PR already MERGED, which
//     routes Done/NextPhase done (the update shipped; the task auto-completes
//     without a human close) and writes no ## Your Move (nothing left for the
//     operator). Any false → ## Review approved:false + Status Failed, NO
//     NextPhase, NO ## Your Move block.
func (s *reviewStep) Run(ctx context.Context, md *agentlib.Markdown) (*agentlib.Result, error) {
	result, err := agentlib.ExtractSection[ResultOutput](ctx, md, "## Result")
	if err != nil || result == nil {
		return nil, errors.Wrapf(ctx, err, "ai_review: extract ## Result section")
	}
	plan, err := agentlib.ExtractSection[PlanOutput](ctx, md, "## Plan")
	if err != nil || plan == nil {
		return nil, errors.Wrapf(ctx, err, "ai_review: extract ## Plan section")
	}

	var notes []string
	if result.PRURL == "" || result.Branch == "" {
		return s.finish(ctx, md, ReviewOutput{
			Approved: false,
			Notes:    "## Result carries no pr_url/branch — nothing to verify",
		}, false)
	}

	checks := ReviewChecks{}
	prAccepted, prMerged := s.checkPR(ctx, result, &checks, &notes)

	// The external advisory set comes from the TASK FRONTMATTER — never from
	// ## Plan, ## Result, or the model's scanner labels (spec 007 DB6). A block
	// that no longer validates at review time fails the review closed; the
	// review has no admission step, so it never escalates needs_input. The note
	// is written here, before the clone, so a clone failure cannot hide it.
	advisory, advisoryErr := parseAdvisoryBlock(ctx, md)
	if advisoryErr != nil {
		notes = append(notes, "advisory frontmatter invalid: "+advisoryErr.Error())
	}

	cloneURL, _ := md.Frontmatter.String("clone_url")
	repo, _ := md.Frontmatter.String("repo")
	authedURL := injectToken(normalizeCloneURLToHTTPS(cloneURL), s.ghToken)

	// Resolve the remote's default branch so the CHANGELOG and tag checks
	// compare against origin/<default> rather than a hardcoded origin/master.
	// A resolution failure fails the review closed: without it there is no
	// base to compare against.
	defaultBranch, _, resolveErr := s.ops.ResolveDefaultBranch(ctx, authedURL)
	if resolveErr != nil {
		notes = append(notes, "resolve default branch failed: "+
			git.RedactToken(resolveErr.Error()))
	}

	workdir := setupWorkdir(md, repo)
	defer func() {
		if err := os.RemoveAll(workdir); err != nil {
			glog.Warningf("ai_review: workdir cleanup failed: path=%s err=%v", workdir, err)
		}
	}()

	if err := s.ops.CloneAtRef(ctx, authedURL, result.Branch, workdir); err != nil {
		// Fail closed: without the fresh worktree no local check can pass.
		notes = append(notes, "fresh worktree clone failed: "+git.RedactToken(err.Error()))
	} else {
		s.checkGates(ctx, workdir, plan, &checks, &notes)
		s.checkAdvisories(ctx, advisory, advisoryErr, workdir, &checks, &notes)
		if resolveErr == nil {
			s.checkChangelog(ctx, workdir, defaultBranch, &checks, &notes)
			s.checkNoNewTag(ctx, workdir, authedURL, defaultBranch, &checks, &notes)
		}
	}

	approved := prAccepted && checks.GateGreen &&
		checks.VulnsClear && checks.ChangelogUnreleased && checks.NoNewTag
	output := ReviewOutput{
		Approved: approved,
		Checks:   checks,
		Notes:    notesFor(notes),
	}
	if output.Approved && !prMerged {
		writeYourMoveSection(ctx, md, result, plan)
	}
	return s.finish(ctx, md, output, prMerged)
}

// finish writes ## Review and maps approved → Done/human_review, or — when
// the PR is already MERGED (the update shipped) — Done/done so the task
// auto-completes; rejected → Failed with NO NextPhase (the controller parks;
// human_review is reserved for end-of-pipeline success).
func (s *reviewStep) finish(
	ctx context.Context,
	md *agentlib.Markdown,
	output ReviewOutput,
	prMerged bool,
) (*agentlib.Result, error) {
	section, err := agentlib.MarshalSectionTyped(ctx, "## Review", output)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "marshal ## Review section")
	}
	md.ReplaceSection(section)

	if output.Approved {
		if prMerged {
			glog.V(2).Infof("ai_review: approved — PR merged, routing done")
			return &agentlib.Result{
				Status:    agentlib.AgentStatusDone,
				NextPhase: domain.TaskPhaseDone.String(),
			}, nil
		}
		glog.V(2).Infof("ai_review: approved — routing human_review")
		return &agentlib.Result{
			Status:    agentlib.AgentStatusDone,
			NextPhase: domain.TaskPhaseHumanReview.String(),
		}, nil
	}
	glog.V(2).Infof("ai_review: rejected — %s", output.Notes)
	return &agentlib.Result{
		Status:  agentlib.AgentStatusFailed,
		Message: "ai_review: " + output.Notes,
	}, nil
}

// checkPR verifies the PR is OPEN and that its observed draft-ness matches
// the configured target. checks.PRDraft keeps reporting the RAW observed
// draft-ness — the match decision lives in the returned verdict, the
// approval flag and the notes, so the serialized pr_draft key does not
// change meaning for downstream consumers. A mismatch means the PR is not
// in the state the agent created it in (someone flipped it) — surfaced for
// the operator, and per the check contract the review fails closed. A MERGED
// PR is the shipped success state and is accepted without notes (the review
// routes approved → done so the task auto-completes); only non-shipped
// states (e.g. CLOSED) surface "pr state is X, expected OPEN" and fail the
// review. The second return value reports the merged state so finish() can
// route done vs human_review.
func (s *reviewStep) checkPR(
	ctx context.Context,
	result *ResultOutput,
	checks *ReviewChecks,
	notes *[]string,
) (accepted, merged bool) {
	state, isDraft, err := s.gh.ViewPR(ctx, result.PRURL)
	if err != nil {
		*notes = append(*notes, "gh pr view failed: "+err.Error())
		return false, false
	}
	checks.PRDraft = isDraft
	if state == "MERGED" {
		// MERGED is the shipped success state — the operator already merged
		// the PR. Accept without notes so the review routes approved → done
		// and the task auto-completes, not re-filed. No draft-ness check: a
		// merged PR is never draft, and checks.PROpen stays false (raw — it
		// is not open).
		return true, true
	}
	checks.PROpen = state == "OPEN"
	if !checks.PROpen {
		*notes = append(*notes, "pr state is "+state+", expected OPEN")
	}
	draftMatches := isDraft == s.prTarget.IsDraft()
	if !draftMatches {
		*notes = append(*notes, "pr draft-ness mismatch: observed draft="+
			strconv.FormatBool(isDraft)+", configured target="+s.prTarget.String())
	}
	return checks.PROpen && draftMatches, false
}

// checkGates independently re-runs every planned gate target on the fresh
// worktree. gate_green is derived from THIS re-execution, never from
// Result.gate_exit (design § 4.4). vulns_clear rides the same run — the
// repo's gate targets wrap the scanners (design § 7.3).
func (s *reviewStep) checkGates(
	ctx context.Context,
	workdir string,
	plan *PlanOutput,
	checks *ReviewChecks,
	notes *[]string,
) {
	if len(plan.GateTargets) == 0 {
		*notes = append(*notes, "plan carries no gate_targets")
		return
	}
	for _, target := range plan.GateTargets {
		tail, exitCode, err := s.gate.RunTarget(ctx, workdir, target)
		if err != nil {
			*notes = append(*notes, "gate target "+target+" red (exit "+
				strconv.Itoa(exitCode)+"): "+tail)
			return
		}
	}
	checks.GateGreen = true
	checks.VulnsClear = true
}

// checkAdvisories derives the external advisory from the task frontmatter and,
// on the fresh worktree at the branch, resolves the installed version of the
// module providing the advisory's package in the repo's module graph. It
// never sets vulns_clear true — it can only clear it, so a satisfied advisory
// can never certify a red gate. A shortfall, a package the graph does not
// carry, an unparseable installed version, and a failing resolution command
// all fail closed. An invalid block fails closed too — parseErr carries it, and the
// note for it was already written by Run. The review never reads the plan's or
// the result's claims about the fix, never escalates needs_input, and never
// skips this check. A nil advisory with a nil parseErr means the task carries
// no advisory block and nothing changes: vulns_clear rides the gate re-run.
func (s *reviewStep) checkAdvisories(
	ctx context.Context,
	advisory *AdvisoryBlock,
	parseErr error,
	workdir string,
	checks *ReviewChecks,
	notes *[]string,
) {
	if parseErr != nil {
		checks.VulnsClear = false
		return
	}
	if advisory == nil {
		return
	}
	modules, err := s.modules.Modules(ctx, workdir)
	if err != nil {
		*notes = append(*notes, "advisory "+advisory.ID+
			": module graph resolution for package "+advisory.Package+
			" failed: "+err.Error())
		checks.VulnsClear = false
		return
	}
	module, found := moduleForPackage(modules, advisory.Package)
	if !found {
		*notes = append(*notes, "advisory "+advisory.ID+": package "+advisory.Package+
			" is not in the module graph — installed version undeterminable")
		checks.VulnsClear = false
		return
	}
	if !semver.IsValid(module.Version) {
		*notes = append(*notes, "advisory "+advisory.ID+": package "+advisory.Package+
			" resolved to module "+module.Path+" with unparseable installed version "+
			module.Version)
		checks.VulnsClear = false
		return
	}
	if semver.Compare(module.Version, advisory.FixedVersion) < 0 {
		*notes = append(*notes, "advisory "+advisory.ID+": package "+advisory.Package+
			" installed "+module.Version+" < required "+advisory.FixedVersion)
		checks.VulnsClear = false
		return
	}
}

// checkChangelog verifies the branch's changelog evidence and introduces NO
// new version header compared to origin/<default> (the release agent finalizes
// versions on merge — a new header here means the update finalized a version,
// which is forbidden). On a from-commits target (`changelog: from-commits` in
// .maintainer.yaml and no `## Unreleased` heading) the entry is the
// conventional commit subject, so the branch must carry one; on every other
// target CHANGELOG.md must carry at least one bullet under ## Unreleased.
func (s *reviewStep) checkChangelog(
	ctx context.Context,
	workdir, defaultBranch string,
	checks *ReviewChecks,
	notes *[]string,
) {
	branchContent, readErr := os.ReadFile(
		filepath.Join(workdir, changelogFileName),
	) // #nosec G304 -- workdir is os.TempDir-rooted; filename is constant
	if readErr != nil && !os.IsNotExist(readErr) {
		*notes = append(*notes, "read CHANGELOG.md failed: "+readErr.Error())
		return
	}
	cfgBytes, cfgErr := s.ops.ShowFile(
		ctx, workdir, "origin/"+defaultBranch, maintainerConfigFileName,
	)
	if cfgErr != nil {
		glog.V(2).Infof(
			"ai_review: read %s failed (hand-written changelog path): %v",
			maintainerConfigFileName, cfgErr,
		)
	}
	if FromCommitsChangelog(ctx, cfgBytes, branchContent) {
		// A from-commits repo needs no CHANGELOG.md edit — and may carry no
		// CHANGELOG.md at all; the commit subject is the entry.
		s.checkFromCommitsChangelog(
			ctx,
			workdir,
			defaultBranch,
			string(branchContent),
			checks,
			notes,
		)
		return
	}
	if readErr != nil {
		*notes = append(*notes, "read CHANGELOG.md failed: "+readErr.Error())
		return
	}
	if !hasUnreleasedBullet(string(branchContent)) {
		*notes = append(*notes, "CHANGELOG has no bullet under ## Unreleased")
		return
	}
	if !s.checkNoNewVersionHeader(ctx, workdir, defaultBranch, string(branchContent), notes) {
		return
	}
	checks.ChangelogUnreleased = true
}

// checkFromCommitsChangelog verifies the from-commits changelog evidence: no
// new version header vs origin/<default> AND at least one conventional commit
// subject on the branch — the commit subject is the changelog entry on this
// path, so a branch of non-conventional subjects ships no entry.
func (s *reviewStep) checkFromCommitsChangelog(
	ctx context.Context,
	workdir, defaultBranch, branchContent string,
	checks *ReviewChecks,
	notes *[]string,
) {
	if !s.checkNoNewVersionHeader(ctx, workdir, defaultBranch, branchContent, notes) {
		return
	}
	subjects, err := s.ops.CommitSubjects(ctx, workdir, "origin/"+defaultBranch)
	if err != nil {
		*notes = append(*notes, "read branch commit subjects failed: "+
			git.RedactToken(err.Error()))
		return
	}
	for _, subject := range subjects {
		select {
		case <-ctx.Done():
			*notes = append(*notes, "read branch commit subjects cancelled")
			return
		default:
		}
		if conventionalEntrySubjectRegexp.MatchString(subject) {
			checks.ChangelogUnreleased = true
			return
		}
	}
	*notes = append(*notes, "no conventional commit subject on the branch "+
		"(from-commits changelog entry: feat|fix|perf|revert)")
}

// checkNoNewVersionHeader compares the branch CHANGELOG.md version headers
// against origin/<default> and returns false with a note when the branch
// introduces a header the base does not carry. A repo with no base CHANGELOG.md
// has an empty base header set (every branch header is legitimate) — do not
// fail the review for a file the writer creates by design.
func (s *reviewStep) checkNoNewVersionHeader(
	ctx context.Context,
	workdir, defaultBranch, branchContent string,
	notes *[]string,
) bool {
	baseRef := "origin/" + defaultBranch
	exists, err := s.ops.FileExistsAtRef(ctx, workdir, baseRef, changelogFileName)
	if err != nil {
		*notes = append(*notes, "read base CHANGELOG failed: "+err.Error())
		return false
	}
	if !exists {
		return true
	}
	masterContent, err := s.ops.ShowFile(ctx, workdir, baseRef, changelogFileName)
	if err != nil {
		*notes = append(*notes, "read base CHANGELOG failed: "+err.Error())
		return false
	}
	masterHeaders := map[string]struct{}{}
	for _, h := range versionHeaderRegexp.FindAllString(string(masterContent), -1) {
		select {
		case <-ctx.Done():
			*notes = append(*notes, "CHANGELOG version header check cancelled")
			return false
		default:
		}
		masterHeaders[h] = struct{}{}
	}
	for _, h := range versionHeaderRegexp.FindAllString(branchContent, -1) {
		select {
		case <-ctx.Done():
			*notes = append(*notes, "CHANGELOG version header check cancelled")
			return false
		default:
		}
		if _, ok := masterHeaders[h]; !ok {
			*notes = append(*notes, "CHANGELOG introduces new version header "+h+
				" — versioning is the release agent's job on merge")
			return false
		}
	}
	return true
}

// checkNoNewTag verifies the remote holds no tag pointing at any commit the
// update branch itself introduced (git ls-remote --tags vs
// git rev-list origin/<default>..HEAD). A tag on a commit already reachable
// from the PR base — legitimate release history on the default branch — is not
// a leak; only a tag at a branch-introduced commit fails the check
// (fail-closed).
func (s *reviewStep) checkNoNewTag(
	ctx context.Context,
	workdir, authedURL, defaultBranch string,
	checks *ReviewChecks,
	notes *[]string,
) {
	branchCommits, err := s.ops.RevList(ctx, workdir, "origin/"+defaultBranch)
	if err != nil {
		*notes = append(*notes, "rev-list failed: "+err.Error())
		return
	}
	tagSHAs, err := s.ops.LsRemoteTags(ctx, authedURL)
	if err != nil {
		*notes = append(*notes, "ls-remote --tags failed: "+git.RedactToken(err.Error()))
		return
	}
	commitSet := map[string]struct{}{}
	for _, sha := range branchCommits {
		commitSet[sha] = struct{}{}
	}
	for _, sha := range tagSHAs {
		if _, ok := commitSet[sha]; ok {
			*notes = append(*notes, "remote tag points at branch commit "+sha+
				" — a tag leaked from the update pipeline")
			return
		}
	}
	checks.NoNewTag = true
}

// hasUnreleasedBullet reports whether the ## Unreleased section contains at
// least one markdown bullet before the next ## heading.
func hasUnreleasedBullet(content string) bool {
	idx := strings.Index(content, "## Unreleased")
	if idx < 0 {
		return false
	}
	body := content[idx+len("## Unreleased"):]
	if next := strings.Index(body, "\n## "); next >= 0 {
		body = body[:next]
	}
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			return true
		}
	}
	return false
}

// notesFor returns a human-readable one-liner naming each failure, or
// "all checks passed" on success.
func notesFor(notes []string) string {
	if len(notes) == 0 {
		return "all checks passed"
	}
	return strings.Join(notes, "; ")
}
