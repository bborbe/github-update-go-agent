// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"context"
	stderrors "errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	agentlib "github.com/bborbe/agent"
	claudelib "github.com/bborbe/agent/claude"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/github-update-go-agent/mocks"
	pkg "github.com/bborbe/github-update-go-agent/pkg"
	"github.com/bborbe/github-update-go-agent/pkg/git"
)

var _ = Describe("buildPRBody task link", func() {
	taskLinkLine := regexp.MustCompile(
		`(?m)^Task: [0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`,
	)

	It("emits a Task: line matching the vault task UUID", func() {
		body := pkg.BuildPRBodyForTest("45cc6f18-5262-458a-aa4f-c88a2b34efd9")
		Expect(taskLinkLine.MatchString(body)).To(BeTrue(), body)
	})

	// Omission is deliberately no longer a buildPRBody behaviour. It used to be,
	// and that is what let 32 unbound PRs through: the line simply vanished and
	// nothing said so. An unusable id now fails the run before a PR exists —
	// asserted at step level in "missing task identifier" below — and
	// buildPRBody emits the line unconditionally so the two can never disagree.
})

const executionTaskMD = `---
task_type: github-update-go
assignee: github-update-go-agent
phase: execution
status: in_progress
repo: bborbe/demo
clone_url: git@github.com:bborbe/demo.git
ref: 6d1f27fabcdef12345678901234567890abcdef1
task_identifier: test-task-1
---

Update Go bborbe/demo

## Plan

` + "```json" + `
{
  "outcome": "ready",
  "has_work": true,
  "go_bump": {"from": "1.26.3", "to": "1.26.5"},
  "dep_updates_expected": true,
  "gate_targets": ["precommit", "check"],
  "vulns": [
    {"id": "GO-2026-1234", "action": "fix", "reason": "patched"},
    {"id": "GO-2026-9999", "action": "fix", "reason": "patched"}
  ]
}
` + "```" + `
`

var _ = Describe("ExecutionStep", func() {
	var (
		ctx    context.Context
		runner *mocks.ClaudeRunnerMock
		ops    *mocks.GitOps
		gh     *mocks.GhCli
		gate   *mocks.GateRunner
		bulk   *mocks.BulkUpdater
		step   agentlib.Step
		md     *agentlib.Markdown
	)

	BeforeEach(func() {
		ctx = context.Background()
		runner = &mocks.ClaudeRunnerMock{}
		ops = &mocks.GitOps{}
		gh = &mocks.GhCli{}
		gate = &mocks.GateRunner{}
		bulk = &mocks.BulkUpdater{}
		bulk.RunReturns(pkg.BulkUpdateResult{Ran: true, Output: "ok"}, nil)
		ops.ResolveDefaultBranchReturns("master", "0cafebabe1234567890abcdef1234567890abcdef", nil)
		step = pkg.NewExecutionStep(
			runner,
			ops,
			gh,
			gate,
			bulk,
			"tok",
			pkg.PRTargetDraft,
			"",
			pkg.UpdateScopeBoth,
		)
		var err error
		md, err = agentlib.ParseMarkdown(ctx, uniqueTaskMD(executionTaskMD))
		Expect(err).To(BeNil())

		runner.RunReturns(&claudelib.ClaudeResult{
			Result: `{"deps_updated": 5, "vulns_fixed": ["GO-2026-1234"], "notes": "ok"}`,
		}, nil)
		gate.RunTargetReturns("", 0, nil)
		ops.ChangedFilesReturns([]string{"go.mod", "go.sum", "CHANGELOG.md"}, nil)
		ops.CommitReturns("abc1234", nil)
		ops.CommittedFilesReturns([]string{"go.mod", "go.sum", "CHANGELOG.md"}, nil)
		gh.CreatePRReturns("https://github.com/bborbe/demo/pull/42", nil)
	})

	Describe("missing task identifier", func() {
		// The negative control for the fail-closed contract: an unusable id must
		// stop the run BEFORE any clone, push or PR, so the fleet pays seconds
		// instead of a full update cycle for a row it could never bind.
		It("fails closed with missing_task_identifier before any git work", func() {
			var err error
			md, err = agentlib.ParseMarkdown(
				ctx, taskIdentifierLine.ReplaceAllString(uniqueTaskMD(executionTaskMD), ""),
			)
			Expect(err).To(BeNil())

			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusFailed))
			Expect(result.Message).To(ContainSubstring("task_identifier"))

			Expect(ops.CloneAtRefCallCount()).To(Equal(0))
			Expect(ops.PushCallCount()).To(Equal(0))
			Expect(gh.CreatePRCallCount()).To(Equal(0))

			out, err := agentlib.ExtractSection[pkg.ResultOutput](ctx, md, "## Result")
			Expect(err).To(BeNil())
			Expect(out.Outcome).To(Equal(pkg.ResultOutcomeFailed))
			Expect(out.ErrorCategory).To(Equal(git.ErrorCategoryMissingTaskIdentifier))
			// The diagnostic that routes the next occurrence: the message must
			// name the keys it did receive, not just report an empty field.
			Expect(out.Error).To(ContainSubstring("frontmatter keys present"))
			Expect(out.Error).To(ContainSubstring("repo"))
		})

		It("fails closed when the identifier is not a canonical UUID", func() {
			var err error
			md, err = agentlib.ParseMarkdown(
				ctx,
				taskIdentifierLine.ReplaceAllString(
					uniqueTaskMD(executionTaskMD), "task_identifier: not-a-uuid"),
			)
			Expect(err).To(BeNil())

			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusFailed))
			Expect(gh.CreatePRCallCount()).To(Equal(0))
			Expect(ops.CloneAtRefCallCount()).To(Equal(0))
		})
	})

	Describe("replay guard", func() {
		BeforeEach(func() {
			section, err := agentlib.MarshalSectionTyped(ctx, "## Result", pkg.ResultOutput{
				Outcome: pkg.ResultOutcomeOpened,
				Branch:  "fix/update-go-6d1f27f",
				PRURL:   "https://github.com/bborbe/demo/pull/42",
			})
			Expect(err).To(BeNil())
			md.ReplaceSection(section)
		})

		It("re-routes to ai_review without redoing side effects", func() {
			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
			Expect(result.NextPhase).To(Equal("ai_review"))
			Expect(ops.CloneAtRefCallCount()).To(Equal(0))
			Expect(ops.PushCallCount()).To(Equal(0))
			Expect(gh.CreatePRCallCount()).To(Equal(0))
		})
	})

	Describe("failed prior ## Result does NOT re-route", func() {
		BeforeEach(func() {
			section, err := agentlib.MarshalSectionTyped(ctx, "## Result", pkg.ResultOutput{
				Outcome: pkg.ResultOutcomeFailed,
				Error:   "gate red",
			})
			Expect(err).To(BeNil())
			md.ReplaceSection(section)
		})

		It("re-runs the pipeline", func() {
			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
			Expect(ops.CloneAtRefCallCount()).To(Equal(1))
		})
	})

	Describe("PR adopt guard (crash window)", func() {
		BeforeEach(func() {
			gh.FindOpenPRByHeadReturns("https://github.com/bborbe/demo/pull/41", nil)
		})

		It("adopts the open PR and writes ## Result without pushing", func() {
			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
			Expect(result.NextPhase).To(Equal("ai_review"))
			Expect(ops.PushCallCount()).To(Equal(0))

			out, err := agentlib.ExtractSection[pkg.ResultOutput](ctx, md, "## Result")
			Expect(err).To(BeNil())
			Expect(out.Outcome).To(Equal(pkg.ResultOutcomeAdopted))
			Expect(out.Branch).To(Equal("fix/update-go-6d1f27f"))
			Expect(out.PRURL).To(Equal("https://github.com/bborbe/demo/pull/41"))
			Expect(ops.RemoteBranchSHACallCount()).To(Equal(0))
		})
	})

	Describe("pushed-branch guard (crash between push and PR create)", func() {
		const pushedSHA = "feedface1234567890abcdef1234567890abcdef"

		BeforeEach(func() {
			ops.RemoteBranchSHAReturns(pushedSHA, nil)
		})

		It("opens a draft PR from the pushed branch without pushing or running gates", func() {
			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
			Expect(result.NextPhase).To(Equal("ai_review"))

			Expect(ops.PushCallCount()).To(Equal(0))
			Expect(ops.SwitchNewBranchCallCount()).To(Equal(0))
			Expect(ops.CommitCallCount()).To(Equal(0))
			// The PR base must be the repo's real default branch, so the
			// resolver runs even on the pushed-branch path.
			Expect(ops.ResolveDefaultBranchCallCount()).To(Equal(1))
			Expect(runner.RunCallCount()).To(Equal(0))
			Expect(gate.RunTargetCallCount()).To(Equal(0))
			Expect(bulk.RunCallCount()).To(Equal(0))

			Expect(ops.CloneAtRefCallCount()).To(Equal(1))
			_, url, ref, _ := ops.CloneAtRefArgsForCall(0)
			Expect(url).To(Equal("https://x-access-token:tok@github.com/bborbe/demo.git"))
			Expect(ref).To(Equal("fix/update-go-6d1f27f"))

			_, lookupURL, lookupBranch := ops.RemoteBranchSHAArgsForCall(0)
			Expect(lookupURL).To(Equal("https://x-access-token:tok@github.com/bborbe/demo.git"))
			Expect(lookupBranch).To(Equal("fix/update-go-6d1f27f"))

			Expect(gh.CreatePRCallCount()).To(Equal(1))
			_, _, base, head, title, body, target, _ := gh.CreatePRArgsForCall(0)
			Expect(base).To(Equal("master"))
			Expect(head).To(Equal("fix/update-go-6d1f27f"))
			Expect(title).To(Equal("update go module dependencies"))
			Expect(target).To(Equal(pkg.PRTargetDraft))
			Expect(body).To(ContainSubstring("gate green: precommit, check (exit 0)"))

			out, err := agentlib.ExtractSection[pkg.ResultOutput](ctx, md, "## Result")
			Expect(err).To(BeNil())
			Expect(out.Outcome).To(Equal(pkg.ResultOutcomeOpened))
			Expect(out.Branch).To(Equal("fix/update-go-6d1f27f"))
			Expect(out.PRURL).To(Equal("https://github.com/bborbe/demo/pull/42"))
		})

		It("opens a ready PR when the deployment configures PRTargetReady", func() {
			step = pkg.NewExecutionStep(
				runner,
				ops,
				gh,
				gate,
				bulk,
				"tok",
				pkg.PRTargetReady,
				"",
				pkg.UpdateScopeBoth,
			)

			_, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			_, _, _, _, _, _, target, _ := gh.CreatePRArgsForCall(0)
			Expect(target).To(Equal(pkg.PRTargetReady))
		})

		It("fails without pushing when CreatePR fails", func() {
			gh.CreatePRReturns("", stderrors.New("gh boom"))

			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusFailed))

			out, err := agentlib.ExtractSection[pkg.ResultOutput](ctx, md, "## Result")
			Expect(err).To(BeNil())
			Expect(out.Outcome).To(Equal(pkg.ResultOutcomeFailed))
			Expect(ops.PushCallCount()).To(Equal(0))
		})

		It("falls through to the normal path when the lookup errors", func() {
			ops.RemoteBranchSHAReturns("", stderrors.New("ls-remote boom"))

			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
			Expect(ops.SwitchNewBranchCallCount()).To(Equal(1))
			Expect(ops.PushCallCount()).To(Equal(1))
			Expect(gh.CreatePRCallCount()).To(Equal(1))
		})
	})

	Describe("from-commits salvage path (pushed-branch guard)", func() {
		BeforeEach(func() {
			ops.RemoteBranchSHAReturns("feedface1234567890abcdef1234567890abcdef", nil)
			ops.CloneAtRefStub = func(_ context.Context, _, _, dir string) error {
				if err := os.MkdirAll(dir, 0o750); err != nil {
					return err
				}
				if err := os.WriteFile(
					filepath.Join(dir, "go.mod"),
					[]byte("module example.com/x\n\ngo 1.26.6\n\nrequire github.com/foo/bar v1.3.0\n"),
					0o600,
				); err != nil {
					return err
				}
				return os.WriteFile(
					filepath.Join(dir, "CHANGELOG.md"),
					[]byte("# Changelog\n\n## v0.1.0\n\n- fix: old\n"),
					0o600,
				)
			}
			ops.ShowFileCalls(func(_ context.Context, _, ref, path string) ([]byte, error) {
				if ref != "origin/master" {
					return nil, stderrors.New("unexpected ref " + ref)
				}
				switch path {
				case ".maintainer.yaml":
					return []byte("release:\n  autoRelease: true\nchangelog: from-commits\n"), nil
				case "go.mod":
					return []byte(
						"module example.com/x\n\ngo 1.26.6\n\nrequire github.com/foo/bar v1.2.0\n",
					), nil
				}
				return nil, stderrors.New("unexpected ShowFile " + path)
			})
		})

		It("opens the PR with the conventional commit subject as title", func() {
			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
			Expect(ops.CommitCallCount()).To(Equal(0))
			Expect(gh.CreatePRCallCount()).To(Equal(1))
			_, _, _, _, title, _, _, _ := gh.CreatePRArgsForCall(0)
			Expect(title).To(Equal("fix: update github.com/foo/bar to v1.3.0"))
		})
	})

	Describe("happy path", func() {
		It(
			"resolves the current HEAD, clones at it, branches deterministically from the pinned ref, pushes, opens a draft PR",
			func() {
				result, err := step.Run(ctx, md)
				Expect(err).To(BeNil())
				Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
				Expect(result.NextPhase).To(Equal("ai_review"))

				_, url, ref, _ := ops.CloneAtRefArgsForCall(0)
				Expect(url).To(Equal("https://x-access-token:tok@github.com/bborbe/demo.git"))
				Expect(ref).To(Equal("0cafebabe1234567890abcdef1234567890abcdef"))

				_, _, branch := ops.SwitchNewBranchArgsForCall(0)
				Expect(branch).To(Equal("fix/update-go-6d1f27f"))

				_, _, pushBranch := ops.PushArgsForCall(0)
				Expect(pushBranch).To(Equal("fix/update-go-6d1f27f"))

				_, _, base, head, title, _, gotTarget, gotLabel := gh.CreatePRArgsForCall(0)
				Expect(base).To(Equal("master"))
				Expect(head).To(Equal("fix/update-go-6d1f27f"))
				Expect(title).To(Equal("update go module dependencies"))
				Expect(gotTarget).To(Equal(pkg.PRTargetDraft))
				Expect(gotLabel).To(Equal(""))
			},
		)

		It("re-runs every planned gate target", func() {
			_, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(gate.RunTargetCallCount()).To(Equal(2))
			_, _, t0 := gate.RunTargetArgsForCall(0)
			_, _, t1 := gate.RunTargetArgsForCall(1)
			Expect([]string{t0, t1}).To(Equal([]string{"precommit", "check"}))
		})

		It("commits the changed files with an explicit pathspec", func() {
			_, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(ops.CommitCallCount()).To(Equal(1))
			_, _, message, paths := ops.CommitArgsForCall(0)
			Expect(message).To(Equal("update go module dependencies"))
			Expect(paths).To(Equal([]string{"go.mod", "go.sum", "CHANGELOG.md"}))
		})

		It("writes a round-trippable ## Result with the vulns-fixed invariant", func() {
			_, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			out, err := agentlib.ExtractSection[pkg.ResultOutput](ctx, md, "## Result")
			Expect(err).To(BeNil())
			Expect(out.Outcome).To(Equal(pkg.ResultOutcomeOpened))
			Expect(out.Branch).To(Equal("fix/update-go-6d1f27f"))
			Expect(out.PRURL).To(Equal("https://github.com/bborbe/demo/pull/42"))
			Expect(out.GateExit).To(Equal(0))
			Expect(out.DepsUpdated).To(Equal(5))
			// invariant: subset of plan fix-action ids
			Expect(out.VulnsFixed).To(Equal([]string{"GO-2026-1234"}))
		})
	})

	Describe("from-commits changelog path", func() {
		var changelogAtCommit string

		BeforeEach(func() {
			changelogAtCommit = ""
			ops.CloneAtRefStub = func(_ context.Context, _, _, dir string) error {
				if err := os.MkdirAll(dir, 0o750); err != nil {
					return err
				}
				if err := os.WriteFile(
					filepath.Join(dir, "go.mod"),
					[]byte("module example.com/x\n\ngo 1.26.6\n\nrequire github.com/foo/bar v1.3.0\n"),
					0o600,
				); err != nil {
					return err
				}
				return os.WriteFile(
					filepath.Join(dir, "CHANGELOG.md"),
					[]byte("# Changelog\n\n## v0.1.0\n\n- fix: old\n"),
					0o600,
				)
			}
			ops.ShowFileCalls(func(_ context.Context, _, ref, path string) ([]byte, error) {
				if ref != "origin/master" {
					return nil, stderrors.New("unexpected ref " + ref)
				}
				switch path {
				case ".maintainer.yaml":
					return []byte("release:\n  autoRelease: true\nchangelog: from-commits\n"), nil
				case "go.mod":
					return []byte(
						"module example.com/x\n\ngo 1.26.6\n\nrequire github.com/foo/bar v1.2.0\n",
					), nil
				}
				return nil, stderrors.New("unexpected ShowFile " + path)
			})
			ops.CommitCalls(
				func(_ context.Context, dir, _ string, _ ...string) (string, error) {
					b, _ := os.ReadFile(filepath.Join(dir, "CHANGELOG.md"))
					changelogAtCommit = string(b)
					return "abc1234", nil
				},
			)
			ops.ChangedFilesReturns([]string{"go.mod", "go.sum"}, nil)
			ops.CommittedFilesReturns([]string{"go.mod", "go.sum"}, nil)
		})

		It(
			"commits a conventional subject naming the module and to-version and leaves CHANGELOG.md untouched",
			func() {
				result, err := step.Run(ctx, md)
				Expect(err).To(BeNil())
				Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
				Expect(ops.CommitCallCount()).To(Equal(1))
				_, _, message, paths := ops.CommitArgsForCall(0)
				Expect(message).To(Equal("fix: update github.com/foo/bar to v1.3.0"))
				Expect(paths).To(Equal([]string{"go.mod", "go.sum"}))
				_, _, _, _, title, _, _, _ := gh.CreatePRArgsForCall(0)
				Expect(title).To(Equal("fix: update github.com/foo/bar to v1.3.0"))
				Expect(changelogAtCommit).To(Equal("# Changelog\n\n## v0.1.0\n\n- fix: old\n"))
				// The CHANGELOG writer did not run, so the post-write re-fetch
				// of the changed set never happened.
				Expect(ops.ChangedFilesCallCount()).To(Equal(1))
			},
		)

		It("drops a stray CHANGELOG.md edit from the commit pathspec", func() {
			ops.ChangedFilesReturns([]string{"go.mod", "go.sum", "CHANGELOG.md"}, nil)
			ops.CommittedFilesReturns([]string{"go.mod", "go.sum"}, nil)
			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
			Expect(ops.CommitCallCount()).To(Equal(1))
			_, _, _, paths := ops.CommitArgsForCall(0)
			Expect(paths).To(Equal([]string{"go.mod", "go.sum"}))
		})
	})

	Describe("non-master default branch", func() {
		BeforeEach(func() {
			ops.ResolveDefaultBranchReturns(
				"main", "0cafebabe1234567890abcdef1234567890abcdef", nil,
			)
		})

		It("opens the PR against main, the repo's resolved default branch", func() {
			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
			Expect(result.NextPhase).To(Equal("ai_review"))

			Expect(gh.CreatePRCallCount()).To(Equal(1))
			_, _, base, head, _, _, _, _ := gh.CreatePRArgsForCall(0)
			Expect(base).To(Equal("main"))
			Expect(head).To(Equal("fix/update-go-6d1f27f"))
		})
	})

	Describe("current-HEAD resolution failure", func() {
		BeforeEach(func() {
			ops.ResolveDefaultBranchReturns(
				"",
				"",
				stderrors.New("git ls-remote --symref HEAD: could not read Username"),
			)
		})

		It("fails naming the resolution step with no clone, no push, no PR", func() {
			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusFailed))
			Expect(result.Message).To(ContainSubstring("resolve current default branch"))
			Expect(ops.CloneAtRefCallCount()).To(Equal(0))
			Expect(ops.PushCallCount()).To(Equal(0))
			Expect(gh.CreatePRCallCount()).To(Equal(0))
		})
	})

	Describe("PRTargetReady passes ready target to the seam", func() {
		BeforeEach(func() {
			step = pkg.NewExecutionStep(
				runner,
				ops,
				gh,
				gate,
				bulk,
				"tok",
				pkg.PRTargetReady,
				"",
				pkg.UpdateScopeBoth,
			)
		})

		It("calls CreatePR with PRTargetReady", func() {
			_, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			_, _, _, _, _, _, gotTarget, _ := gh.CreatePRArgsForCall(0)
			Expect(gotTarget).To(Equal(pkg.PRTargetReady))
		})

		Describe("AutoMergeLabel passes the label to the seam", func() {
			BeforeEach(func() {
				step = pkg.NewExecutionStep(
					runner,
					ops,
					gh,
					gate,
					bulk,
					"tok",
					pkg.PRTargetDraft,
					"auto-merge",
					pkg.UpdateScopeBoth,
				)
			})

			It("calls CreatePR with the auto-merge label", func() {
				_, err := step.Run(ctx, md)
				Expect(err).To(BeNil())
				_, _, _, _, _, _, _, gotLabel := gh.CreatePRArgsForCall(0)
				Expect(gotLabel).To(Equal("auto-merge"))
			})
		})
	})

	Describe("update_scope bulk gating", func() {
		It("runs the bulk dep update by default (update_scope=both)", func() {
			_, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(bulk.RunCallCount()).To(Equal(1))
		})

		It("skips the bulk dep update when frontmatter update_scope=golang", func() {
			var err error
			md, err = agentlib.ParseMarkdown(
				ctx,
				`---
repo: bborbe/demo
clone_url: git@github.com:bborbe/demo.git
ref: 6d1f27fabcdef12345678901234567890abcdef1
task_identifier: 00000000-0000-4000-8000-000000000001
update_scope: golang
---

body
`+"```json"+`
{"outcome":"ready","has_work":true,"go_bump":{"from":"1.26.3","to":"1.26.5"},"gate_targets":["precommit"]}
`+"```"+`
`)
			Expect(err).To(BeNil())
			_, err = step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(bulk.RunCallCount()).To(Equal(0))
		})

		It(
			"skips the bulk dep update when the task carries an advisory block (update_scope=deps)",
			func() {
				md, err := agentlib.ParseMarkdown(
					ctx,
					`---
repo: bborbe/demo
clone_url: git@github.com:bborbe/demo.git
ref: 6d1f27fabcdef12345678901234567890abcdef1
task_identifier: 00000000-0000-4000-8000-000000000002
update_scope: deps
advisory:
  id: GO-2021-0113
  package: golang.org/x/text
  fixed_version: v0.3.7
  source: osv
---

body

## Plan

`+"```json"+`
{"outcome":"ready","has_work":true,"go_bump":{"from":"1.26.3","to":"1.26.5"},"dep_updates_expected":true,"gate_targets":["precommit"],"vulns":[{"id":"GO-2021-0113","package":"golang.org/x/text","fixed_version":"v0.3.7","scanner":"external:osv","action":"fix"}]}
`+"```"+`
`)
				Expect(err).To(BeNil())
				_, err = step.Run(ctx, md)
				Expect(err).To(BeNil())

				// The deterministic sweep is what overshoots the advisory's
				// fixed_version — it must not run on an advisory-driven task.
				Expect(bulk.RunCallCount()).To(Equal(0))

				// And the model must not be told to run it either: the "ALREADY
				// DONE" section would say the sweep ran, and "DID NOT RUN" would
				// instruct it to re-run the sweep by hand. Only the advisory
				// skip is acceptable.
				_, prompt := runner.RunArgsForCall(0)
				Expect(prompt).To(ContainSubstring("## Bulk update — SKIPPED"))
				Expect(prompt).To(ContainSubstring("advisory"))
				Expect(prompt).NotTo(ContainSubstring("## Bulk update — ALREADY DONE"))
				Expect(prompt).NotTo(ContainSubstring("## Bulk update — DID NOT RUN"))
			},
		)
	})

	Describe("vuln-scoped bulk gating", func() {
		It("skips the sweep and names the listed IDs on a vuln-scoped task", func() {
			md, err := agentlib.ParseMarkdown(
				ctx,
				`---
repo: bborbe/demo
clone_url: git@github.com:bborbe/demo.git
ref: 6d1f27fabcdef12345678901234567890abcdef1
task_identifier: 00000000-0000-4000-8000-000000000003
vulns:
  - GO-2021-0113
  - CVE-2021-38561
vuln_count: 2
---

body

## Plan

`+"```json"+`
{"outcome":"ready","has_work":true,"dep_updates_expected":false,"gate_targets":["precommit"],"vulns":[{"id":"GO-2021-0113","package":"golang.org/x/text","fixed_version":"v0.3.7","action":"fix"},{"id":"CVE-2021-38561","package":"golang.org/x/text","fixed_version":"v0.3.8","action":"fix"}]}
`+"```"+`
`)
			Expect(err).To(BeNil())
			_, err = step.Run(ctx, md)
			Expect(err).To(BeNil())

			// The sweep is a superset of every listed fixed_version — it must
			// not run on a vuln-scoped task.
			Expect(bulk.RunCallCount()).To(Equal(0))

			_, prompt := runner.RunArgsForCall(0)
			Expect(prompt).To(ContainSubstring("## Bulk update — SKIPPED"))
			Expect(prompt).To(ContainSubstring("vuln-scoped"))
			Expect(prompt).To(ContainSubstring("GO-2021-0113"))
			Expect(prompt).To(ContainSubstring("CVE-2021-38561"))
			Expect(prompt).NotTo(ContainSubstring("## Bulk update — ALREADY DONE"))
			Expect(prompt).NotTo(ContainSubstring("## Bulk update — DID NOT RUN"))
		})

		It("advisory priority: the advisory path wins when both blocks are present", func() {
			md, err := agentlib.ParseMarkdown(
				ctx,
				`---
repo: bborbe/demo
clone_url: git@github.com:bborbe/demo.git
ref: 6d1f27fabcdef12345678901234567890abcdef1
task_identifier: 00000000-0000-4000-8000-000000000004
vulns:
  - GO-2021-0113
advisory:
  id: GO-2021-0113
  package: golang.org/x/text
  fixed_version: v0.3.7
  source: osv
---

body

## Plan

`+"```json"+`
{"outcome":"ready","has_work":true,"gate_targets":["precommit"],"vulns":[{"id":"GO-2021-0113","package":"golang.org/x/text","fixed_version":"v0.3.7","scanner":"external:osv","action":"fix"}]}
`+"```"+`
`)
			Expect(err).To(BeNil())
			_, err = step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(bulk.RunCallCount()).To(Equal(0))

			_, prompt := runner.RunArgsForCall(0)
			Expect(prompt).To(ContainSubstring("carries an `advisory` block"))
			// The negative assertion is load-bearing: the advisory ID is in the
			// prompt either way, so only its absence proves priority held.
			Expect(prompt).NotTo(ContainSubstring("vuln-scoped"))
		})

		It("fails a vuln-scoped task whose malformed list is invalid", func() {
			md, err := agentlib.ParseMarkdown(
				ctx,
				`---
repo: bborbe/demo
clone_url: git@github.com:bborbe/demo.git
ref: 6d1f27fabcdef12345678901234567890abcdef1
task_identifier: 00000000-0000-4000-8000-000000000005
vulns: not-a-list
---

body

## Plan

`+"```json"+`
{"outcome":"ready","has_work":true,"gate_targets":["precommit"]}
`+"```"+`
`)
			Expect(err).To(BeNil())
			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusFailed))
			Expect(result.Message).To(ContainSubstring("vulns"))
			Expect(bulk.RunCallCount()).To(Equal(0))
		})

		It("never widens: a red gate fails the run and opens no PR", func() {
			gate.RunTargetReturnsOnCall(0, "", 0, nil)
			gate.RunTargetReturnsOnCall(
				1,
				"trivy found CVE-X",
				2,
				stderrors.New("make check failed"),
			)
			gate.RunTargetReturnsOnCall(2, "", 0, nil)
			gate.RunTargetReturnsOnCall(
				3,
				"trivy found CVE-X",
				2,
				stderrors.New("make check failed"),
			)
			md, err := agentlib.ParseMarkdown(
				ctx,
				`---
repo: bborbe/demo
clone_url: git@github.com:bborbe/demo.git
ref: 6d1f27fabcdef12345678901234567890abcdef1
task_identifier: 00000000-0000-4000-8000-000000000006
vulns:
  - GO-2021-0113
---

body

## Plan

`+"```json"+`
{"outcome":"ready","has_work":true,"gate_targets":["precommit","check"],"vulns":[{"id":"GO-2021-0113","package":"golang.org/x/text","fixed_version":"v0.3.7","action":"fix"}]}
`+"```"+`
`)
			Expect(err).To(BeNil())
			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusFailed))
			Expect(gh.CreatePRCallCount()).To(Equal(0))
			Expect(bulk.RunCallCount()).To(Equal(0))

			_, prompt := runner.RunArgsForCall(0)
			Expect(prompt).To(ContainSubstring("never widen"))
			Expect(prompt).NotTo(ContainSubstring("## Bulk update — ALREADY DONE"))
		})
	})

	Describe("red gate after claude", func() {
		BeforeEach(func() {
			// First gate run: precommit green, check red. The repair sub-call
			// runs, then the second gate run repeats the same verdict.
			gate.RunTargetReturnsOnCall(0, "", 0, nil)
			gate.RunTargetReturnsOnCall(
				1,
				"trivy found CVE-X",
				2,
				stderrors.New("make check failed"),
			)
			gate.RunTargetReturnsOnCall(2, "", 0, nil)
			gate.RunTargetReturnsOnCall(
				3,
				"trivy found CVE-X",
				2,
				stderrors.New("make check failed"),
			)
		})

		It(
			"fails after one repair attempt with the failing target + tail; no commit/push/PR",
			func() {
				result, err := step.Run(ctx, md)
				Expect(err).To(BeNil())
				Expect(result.Status).To(Equal(agentlib.AgentStatusFailed))
				Expect(result.Message).To(HavePrefix("execution: "))
				Expect(result.Message).To(ContainSubstring(`gate target "check" failed`))
				Expect(result.Message).To(ContainSubstring("trivy found CVE-X"))
				Expect(ops.CommitCallCount()).To(Equal(0))
				Expect(ops.PushCallCount()).To(Equal(0))
				Expect(gh.CreatePRCallCount()).To(Equal(0))

				// execution sub-call + exactly one repair sub-call.
				Expect(runner.RunCallCount()).To(Equal(2))

				out, rerr := agentlib.ExtractSection[pkg.ResultOutput](ctx, md, "## Result")
				Expect(rerr).To(BeNil())
				Expect(out.Outcome).To(Equal(pkg.ResultOutcomeFailed))
				Expect(out.FailedTarget).To(Equal("check"))
				Expect(out.GateExit).To(Equal(2))
			},
		)
	})

	Describe("gate repair cycle", func() {
		BeforeEach(func() {
			// First gate run: precommit green, check red.
			gate.RunTargetReturnsOnCall(0, "", 0, nil)
			gate.RunTargetReturnsOnCall(
				1,
				"trivy found CVE-X",
				2,
				stderrors.New("make check failed"),
			)
		})

		It("repairs once, re-runs every gate target, and opens the PR when green", func() {
			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
			Expect(result.NextPhase).To(Equal("ai_review"))

			// execution sub-call + exactly one repair sub-call.
			Expect(runner.RunCallCount()).To(Equal(2))
			_, repairPrompt := runner.RunArgsForCall(1)
			Expect(repairPrompt).To(ContainSubstring("check"))
			Expect(repairPrompt).To(ContainSubstring("trivy found CVE-X"))

			// Every target is re-run after the repair: 2 targets × 2 runs.
			Expect(gate.RunTargetCallCount()).To(Equal(4))
			Expect(ops.CommitCallCount()).To(Equal(1))
			Expect(ops.PushCallCount()).To(Equal(1))
			Expect(gh.CreatePRCallCount()).To(Equal(1))
		})

		It("still opens the PR when the repair sub-call errors but the gates go green", func() {
			runner.RunReturnsOnCall(1, nil, stderrors.New("repair sub-call died"))

			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
			Expect(result.NextPhase).To(Equal("ai_review"))
			Expect(runner.RunCallCount()).To(Equal(2))
			Expect(gh.CreatePRCallCount()).To(Equal(1))
		})

		It("does not call repair when the first gate run is green", func() {
			gate.RunTargetReturnsOnCall(0, "", 0, nil)
			gate.RunTargetReturnsOnCall(1, "", 0, nil)

			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
			Expect(runner.RunCallCount()).To(Equal(1))
		})

		It("skips the repair when the job budget is too small and fails as a red gate", func() {
			shortCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()

			result, err := step.Run(shortCtx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusFailed))
			Expect(result.Message).To(ContainSubstring(`gate target "check" failed`))
			// Only the execution sub-call ran — no repair.
			Expect(runner.RunCallCount()).To(Equal(1))
			Expect(ops.CommitCallCount()).To(Equal(0))
			Expect(gh.CreatePRCallCount()).To(Equal(0))
		})
	})

	Describe("salvage after claude failure", func() {
		BeforeEach(func() {
			runner.RunReturns(nil, stderrors.New("claude died"))
			gate.RunTargetReturns(
				"trivy found CVE-X",
				2,
				stderrors.New("make check failed"),
			)
		})

		It("never calls the gate repair — red gates fail with the claude cause", func() {
			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusFailed))
			Expect(result.Message).To(ContainSubstring("claude died"))
			Expect(runner.RunCallCount()).To(Equal(1))
			Expect(ops.CommitCallCount()).To(Equal(0))
			Expect(gh.CreatePRCallCount()).To(Equal(0))
		})

		Context("gates green", func() {
			BeforeEach(func() {
				gate.RunTargetReturns("", 0, nil)
			})

			It("salvages as a PR at the configured target (ready), not forced draft", func() {
				step = pkg.NewExecutionStep(
					runner,
					ops,
					gh,
					gate,
					bulk,
					"tok",
					pkg.PRTargetReady,
					"",
					pkg.UpdateScopeBoth,
				)
				result, err := step.Run(ctx, md)
				Expect(err).To(BeNil())
				Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
				Expect(gh.CreatePRCallCount()).To(Equal(1))
				_, _, _, _, _, _, gotTarget, _ := gh.CreatePRArgsForCall(0)
				Expect(gotTarget).To(Equal(pkg.PRTargetReady))
			})

			It("salvages as a draft PR when the configured target is draft", func() {
				result, err := step.Run(ctx, md)
				Expect(err).To(BeNil())
				Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
				Expect(gh.CreatePRCallCount()).To(Equal(1))
				_, _, _, _, _, _, gotTarget, _ := gh.CreatePRArgsForCall(0)
				Expect(gotTarget).To(Equal(pkg.PRTargetDraft))
			})
		})
	})

	Describe("no-effective-change guard", func() {
		Context("only CHANGELOG.md changed (go-skeleton PR #51 incident)", func() {
			BeforeEach(func() {
				ops.ChangedFilesReturns([]string{"CHANGELOG.md"}, nil)
			})

			It("skips commit/push/PR and writes outcome=no_update_needed, routed to done", func() {
				result, err := step.Run(ctx, md)
				Expect(err).To(BeNil())
				Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
				Expect(result.NextPhase).To(Equal("done"))
				Expect(ops.CommitCallCount()).To(Equal(0))
				Expect(ops.PushCallCount()).To(Equal(0))
				Expect(gh.CreatePRCallCount()).To(Equal(0))

				out, rerr := agentlib.ExtractSection[pkg.ResultOutput](ctx, md, "## Result")
				Expect(rerr).To(BeNil())
				Expect(out.Outcome).To(Equal(pkg.ResultOutcomeNoUpdateNeeded))
			})
		})

		Context("image toolchain below the planned go bump", func() {
			BeforeEach(func() {
				ops.ChangedFilesReturns([]string{"CHANGELOG.md"}, nil)
				DeferCleanup(pkg.SetToolchainVersionForTest("go1.26.4"))
			})

			It("fails instead of completing, naming both versions on the ## Plan", func() {
				result, err := step.Run(ctx, md)
				Expect(err).To(BeNil())
				Expect(result.Status).To(Equal(agentlib.AgentStatusFailed))
				Expect(result.NextPhase).To(Equal("human_review"))
				Expect(ops.CommitCallCount()).To(Equal(0))
				Expect(gh.CreatePRCallCount()).To(Equal(0))

				plan, perr := agentlib.ExtractSection[pkg.PlanOutput](ctx, md, "## Plan")
				Expect(perr).To(BeNil())
				Expect(plan.Outcome).To(Equal(pkg.PlanOutcomeFailed))
				Expect(plan.Reason).To(ContainSubstring("1.26.4"))
				Expect(plan.Reason).To(ContainSubstring("1.26.5"))
			})
		})

		Context("planned go bump carries the v prefix ensureGoBump writes", func() {
			BeforeEach(func() {
				ops.ChangedFilesReturns([]string{"CHANGELOG.md"}, nil)
				DeferCleanup(pkg.SetToolchainVersionForTest("go1.26.4"))
				var err error
				md, err = agentlib.ParseMarkdown(ctx, uniqueTaskMD(strings.Replace(
					executionTaskMD, `"to": "1.26.5"`, `"to": "v1.26.5"`, 1)))
				Expect(err).To(BeNil())
			})

			It("still fails instead of completing", func() {
				result, err := step.Run(ctx, md)
				Expect(err).To(BeNil())
				Expect(result.Status).To(Equal(agentlib.AgentStatusFailed))
				Expect(result.NextPhase).To(Equal("human_review"))
				Expect(ops.CommitCallCount()).To(Equal(0))
				Expect(gh.CreatePRCallCount()).To(Equal(0))
			})
		})

		Context("no changed files at all", func() {
			BeforeEach(func() {
				ops.ChangedFilesReturns([]string{}, nil)
			})

			It("skips commit/push/PR and writes outcome=no_update_needed, routed to done", func() {
				result, err := step.Run(ctx, md)
				Expect(err).To(BeNil())
				Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
				Expect(result.NextPhase).To(Equal("done"))
				Expect(ops.CommitCallCount()).To(Equal(0))
				Expect(ops.PushCallCount()).To(Equal(0))
				Expect(gh.CreatePRCallCount()).To(Equal(0))

				out, rerr := agentlib.ExtractSection[pkg.ResultOutput](ctx, md, "## Result")
				Expect(rerr).To(BeNil())
				Expect(out.Outcome).To(Equal(pkg.ResultOutcomeNoUpdateNeeded))
			})
		})

		Context("real changes present alongside CHANGELOG.md", func() {
			It("keeps current behavior — commit, push, and PR still happen", func() {
				// ops.ChangedFilesReturns default from outer BeforeEach:
				// []string{"go.mod", "go.sum", "CHANGELOG.md"}
				result, err := step.Run(ctx, md)
				Expect(err).To(BeNil())
				Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
				Expect(result.NextPhase).To(Equal("ai_review"))
				Expect(ops.CommitCallCount()).To(Equal(1))
				Expect(ops.PushCallCount()).To(Equal(1))
				Expect(gh.CreatePRCallCount()).To(Equal(1))

				out, rerr := agentlib.ExtractSection[pkg.ResultOutput](ctx, md, "## Result")
				Expect(rerr).To(BeNil())
				Expect(out.Outcome).To(Equal(pkg.ResultOutcomeOpened))
			})
		})
	})

	Describe("workflow-edit guard", func() {
		BeforeEach(func() {
			ops.ChangedFilesReturns(
				[]string{"go.mod", ".github/workflows/ci.yml"},
				nil,
			)
		})

		It("refuses to commit changes under .github/workflows/", func() {
			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusFailed))
			Expect(result.Message).To(ContainSubstring(".github/workflows/ci.yml"))
			Expect(ops.CommitCallCount()).To(Equal(0))
			Expect(ops.PushCallCount()).To(Equal(0))
		})

		Context("legit workflow regeneration (the update's own doing)", func() {
			BeforeEach(func() {
				// The maintainer dep-bump rewrote .github/workflows/ci.yml in the
				// working tree (content differs from origin/master's base) as a
				// deterministic side-effect of the update's own tooling. The
				// guard must commit it, not refuse — and the post-commit guard
				// must recognize the committed regenerated file as legitimate.
				ops.CommittedFilesReturns(
					[]string{"go.mod", ".github/workflows/ci.yml"},
					nil,
				)
				ops.CloneAtRefCalls(func(ctx context.Context, _, _, workdir string) error {
					if err := os.MkdirAll(filepath.Join(workdir, ".github", "workflows"), 0o755); err != nil {
						return err
					}
					return os.WriteFile(
						filepath.Join(workdir, ".github", "workflows", "ci.yml"),
						[]byte("regenerated ci\n"),
						0o644,
					)
				})
				ops.ShowFileCalls(func(_ context.Context, _, ref, path string) ([]byte, error) {
					if ref != "origin/master" || path != ".github/workflows/ci.yml" {
						return nil, stderrors.New("unexpected ShowFile")
					}
					return []byte("original ci\n"), nil
				})
			})

			It("commits the legitimately-regenerated workflow file", func() {
				result, err := step.Run(ctx, md)
				Expect(err).To(BeNil())
				Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
				Expect(result.NextPhase).To(Equal("ai_review"))
				Expect(ops.CommitCallCount()).To(Equal(1))
				_, _, _, paths := ops.CommitArgsForCall(0)
				Expect(paths).To(ContainElement(".github/workflows/ci.yml"))
				Expect(ops.PushCallCount()).To(Equal(1))
				Expect(gh.CreatePRCallCount()).To(Equal(1))
			})
		})

		Context("no-op workflow regeneration", func() {
			BeforeEach(func() {
				// The regeneration produced content byte-identical to base — a
				// no-op. The guard must skip it (exclude from the commit) instead
				// of hard-failing. The CHANGELOG step re-fetches the changed set
				// after the guard drops the no-op file, so the second fetch no
				// longer lists it (matching a real git status where the regenerated
				// file equals origin/master).
				ops.ChangedFilesReturnsOnCall(
					0,
					[]string{"go.mod", ".github/workflows/ci.yml"},
					nil,
				)
				ops.ChangedFilesReturnsOnCall(
					1,
					[]string{"go.mod"},
					nil,
				)
				ops.CloneAtRefCalls(func(ctx context.Context, _, _, workdir string) error {
					if err := os.MkdirAll(filepath.Join(workdir, ".github", "workflows"), 0o755); err != nil {
						return err
					}
					return os.WriteFile(
						filepath.Join(workdir, ".github", "workflows", "ci.yml"),
						[]byte("same ci\n"),
						0o644,
					)
				})
				ops.ShowFileCalls(func(_ context.Context, _, ref, path string) ([]byte, error) {
					if ref != "origin/master" || path != ".github/workflows/ci.yml" {
						return nil, stderrors.New("unexpected ShowFile")
					}
					return []byte("same ci\n"), nil
				})
			})

			It("skips the no-op workflow file and commits the rest", func() {
				result, err := step.Run(ctx, md)
				Expect(err).To(BeNil())
				Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
				Expect(result.NextPhase).To(Equal("ai_review"))
				Expect(ops.CommitCallCount()).To(Equal(1))
				_, _, _, paths := ops.CommitArgsForCall(0)
				Expect(paths).NotTo(ContainElement(".github/workflows/ci.yml"))
				Expect(ops.PushCallCount()).To(Equal(1))
				Expect(gh.CreatePRCallCount()).To(Equal(1))
			})
		})
	})

	Describe("missing ## Plan", func() {
		BeforeEach(func() {
			var err error
			md, err = agentlib.ParseMarkdown(ctx, `---
repo: bborbe/demo
clone_url: git@github.com:bborbe/demo.git
ref: 6d1f27fabcdef12345678901234567890abcdef1
task_identifier: 00000000-0000-4000-8000-000000000007
---

body
`)
			Expect(err).To(BeNil())
		})

		It("fails without side effects", func() {
			result, err := step.Run(ctx, md)
			Expect(err).To(BeNil())
			Expect(result.Status).To(Equal(agentlib.AgentStatusFailed))
			Expect(ops.CloneAtRefCallCount()).To(Equal(0))
		})
	})

	Describe("validatePlan mirrors planning's scope-aware decision", func() {
		var (
			planMD *agentlib.Markdown
			step   agentlib.Step
		)

		BeforeEach(func() {
			step = pkg.NewExecutionStep(
				nil, nil, nil, nil, nil,
				"tok",
				pkg.PRTargetDraft,
				"",
				pkg.UpdateScopeDeps,
			)
		})

		// Regression: bborbe/log, 2026-08-19. The model returned
		// outcome=no_update_needed + has_work=false while dep_updates_expected=true.
		// v0.9.3 fixed PLANNING to route this to execution; this guard re-rejected
		// it by trusting plan.HasWork — so the contradiction was fixed and then
		// re-blocked downstream. Same root class as the planning `||`.
		It("accepts a plan whose model labels say no work but whose fields show deps work", func() {
			var err error
			planMD, err = agentlib.ParseMarkdown(ctx, `---
repo: bborbe/log
clone_url: git@github.com:bborbe/log.git
ref: 6d1f27fabcdef12345678901234567890abcdef1
---

body

## Plan

`+"```json"+`
{
  "outcome": "no_update_needed",
  "has_work": false,
  "dep_updates_expected": true,
  "gate_targets": ["precommit"]
}
`+"```"+`
`)
			Expect(err).To(BeNil())

			plan, err := pkg.ValidatePlan(step, planMD, pkg.UpdateScopeDeps)
			Expect(err).To(BeNil())
			Expect(plan.DepUpdatesExpected).To(BeTrue())
		})

		It("accepts a ready plan under both scope", func() {
			var err error
			planMD, err = agentlib.ParseMarkdown(ctx, uniqueTaskMD(executionTaskMD))
			Expect(err).To(BeNil())

			_, err = pkg.ValidatePlan(step, planMD, pkg.UpdateScopeDeps)
			Expect(err).To(BeNil())
		})

		It("rejects a plan with genuinely no in-scope work", func() {
			var err error
			planMD, err = agentlib.ParseMarkdown(ctx, `---
repo: bborbe/demo
clone_url: git@github.com:bborbe/demo.git
ref: 6d1f27fabcdef12345678901234567890abcdef1
---

body

## Plan

`+"```json"+`
{
  "outcome": "ready",
  "has_work": true,
  "dep_updates_expected": false,
  "gate_targets": ["precommit"]
}
`+"```"+`
`)
			Expect(err).To(BeNil())

			_, err = pkg.ValidatePlan(step, planMD, pkg.UpdateScopeDeps)
			Expect(err).NotTo(BeNil())
		})

		It("ignores a stale go bump on a deps-scope plan", func() {
			var err error
			planMD, err = agentlib.ParseMarkdown(ctx, `---
repo: bborbe/demo
clone_url: git@github.com:bborbe/demo.git
ref: 6d1f27fabcdef12345678901234567890abcdef1
---

body

## Plan

`+"```json"+`
{
  "outcome": "no_update_needed",
  "has_work": false,
  "go_bump": {"from": "1.26.3", "to": "1.26.5"},
  "dep_updates_expected": false,
  "gate_targets": ["precommit"]
}
`+"```"+`
`)
			Expect(err).To(BeNil())

			_, err = pkg.ValidatePlan(step, planMD, pkg.UpdateScopeDeps)
			Expect(err).NotTo(BeNil())
		})
	})
})
