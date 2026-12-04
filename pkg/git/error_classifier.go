// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package git

import "strings"

// ErrorCategory is the closed enum returned by ClassifyError. The steps
// branch on these values to compose actionable failure messages.
//
// The set is CLOSED — adding a new category requires a design amendment.
type ErrorCategory string

const (
	// ErrorCategoryAuth — git server rejected credentials (401/403, missing username).
	ErrorCategoryAuth ErrorCategory = "auth"
	// ErrorCategoryRepoNotFound — clone target does not exist on the server (404).
	// NOTE: GitHub returns "Repository not found" for BOTH a typo'd repo URL
	// AND an unauthenticated request for a private repo. The watcher emit +
	// App-IAT auth eliminate the private-repo confounder upstream, so a 404
	// truly means the repo does not exist (mirrors github-releaser-agent).
	ErrorCategoryRepoNotFound ErrorCategory = "repo_not_found"
	// ErrorCategoryProtectedBranchRejected — branch protection rejected the push.
	ErrorCategoryProtectedBranchRejected ErrorCategory = "protected_branch_rejected"
	// ErrorCategoryPushNonFastForward — remote moved between clone and push;
	// controller retry will re-fetch.
	ErrorCategoryPushNonFastForward ErrorCategory = "push_non_fast_forward"
	// ErrorCategoryUnexpectedDiff — the update commit touched a forbidden path
	// (.github/workflows/**). Set DIRECTLY by the execution step's
	// committed-files guard, NOT by ClassifyError — it is a semantic assertion
	// on the file set, so there is no stderr fragment to match.
	ErrorCategoryUnexpectedDiff ErrorCategory = "unexpected_diff"
	// ErrorCategoryPermissionDenied — a Claude sub-call tool invocation was
	// refused by the CLI allowlist. Amendment 2026-08-20: added after a run
	// whose only fault was a denied `grep` retried until the Job's 1800s
	// deadline killed it, recording error_category "unknown" and discarding a
	// green update. "unknown" made a permissions bug look like a timeout,
	// which is exactly the confusion this category removes.
	//
	// Unlike the git categories, the matched text comes from the Claude CLI's
	// stdout tail (wrapped into the error by the runner), not from git stderr.
	ErrorCategoryPermissionDenied ErrorCategory = "permission_denied"
	// ErrorCategoryMissingTaskIdentifier — the task frontmatter carries no
	// usable `task_identifier` (absent, non-string, empty, or not a canonical
	// UUID), so the PR body could not carry the `Task:` line that binds the PR
	// to its task. Set DIRECTLY by the execution step, NOT by ClassifyError —
	// like ErrorCategoryUnexpectedDiff it is a semantic assertion with no
	// stderr fragment to match.
	//
	// Amendment 2026-12-04: the previous behaviour was to omit the line and
	// open the PR anyway, which put 32 unattributable rows into the open
	// population from this one fleet. Failing closed with its own category is
	// what makes that visible as one cause instead of 32 unrelated failures.
	ErrorCategoryMissingTaskIdentifier ErrorCategory = "missing_task_identifier"
	// ErrorCategoryUnknown — message does not match any known fragment. Bug
	// signal: if this fires repeatedly, add a new substring to the table.
	ErrorCategoryUnknown ErrorCategory = "unknown"
)

// classifierEntry maps a substring fragment to a category. Order matters:
// more-specific fragments must come first (protected-branch tokens before
// generic push errors).
type classifierEntry struct {
	Fragment string
	Category ErrorCategory
}

// classifierTable is the canonical substring→category mapping. Distinct
// fragment per category — adding entries requires a design amendment.
var classifierTable = []classifierEntry{
	// Claude CLI permission refusal (execution/planning sub-call). Listed
	// first: these fragments come from the CLI's stdout tail and cannot
	// collide with git stderr text.
	{Fragment: "requires approval", Category: ErrorCategoryPermissionDenied},
	{Fragment: "Claude requested permissions", Category: ErrorCategoryPermissionDenied},
	{Fragment: "permission denied by allowlist", Category: ErrorCategoryPermissionDenied},
	// Protected-branch fragments (push step).
	{Fragment: "protected branch", Category: ErrorCategoryProtectedBranchRejected},
	{Fragment: "GH006", Category: ErrorCategoryProtectedBranchRejected},
	{Fragment: "Required reviews", Category: ErrorCategoryProtectedBranchRejected},
	{Fragment: "required status checks", Category: ErrorCategoryProtectedBranchRejected},
	// Non-fast-forward (push step).
	{Fragment: "non-fast-forward", Category: ErrorCategoryPushNonFastForward},
	{
		Fragment: "Updates were rejected because the remote contains work",
		Category: ErrorCategoryPushNonFastForward,
	},
	// Repo not found (clone step).
	{Fragment: "Repository not found", Category: ErrorCategoryRepoNotFound},
	{Fragment: "returned error: 404", Category: ErrorCategoryRepoNotFound},
	// Auth (clone step).
	{Fragment: "Authentication failed", Category: ErrorCategoryAuth},
	{Fragment: "could not read Username", Category: ErrorCategoryAuth},
	{Fragment: "returned error: 403", Category: ErrorCategoryAuth},
	{Fragment: "returned error: 401", Category: ErrorCategoryAuth},
}

// ClassifyError maps a git stderr-wrapped error to the closed enum.
//
// Returns the empty-string sentinel `ErrorCategory("")` when err is nil —
// this distinguishes "no error to classify" from ErrorCategoryUnknown
// ("an error occurred but no fragment matched").
//
// unexpected_diff is NEVER returned by this function — that category is set
// by the execution step's guard layer, not at the git-stderr layer.
func ClassifyError(err error) ErrorCategory {
	if err == nil {
		return ErrorCategory("")
	}
	msg := err.Error()
	for _, entry := range classifierTable {
		if strings.Contains(msg, entry.Fragment) {
			return entry.Category
		}
	}
	return ErrorCategoryUnknown
}
