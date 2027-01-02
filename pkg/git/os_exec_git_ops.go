// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package git

import (
	"bytes"
	"context"
	stderrors "errors"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/bborbe/errors"
	"github.com/golang/glog"
)

// BotIdentity holds the commit author/committer identity. Hardcoded
// intentionally: the only consumer is github-update-go-agent, and a single
// value is the contract (mirrors github-releaser-agent).
type BotIdentity struct {
	Name  string
	Email string
}

// DefaultBotIdentity returns the fleet-standard bot identity. The osExecGitOps
// struct reads this internally on every Commit — there is no override path.
// Exposed publicly for test assertions.
func DefaultBotIdentity() BotIdentity {
	return BotIdentity{
		Name:  "Benjamin Borbe",
		Email: "bborbe@users.noreply.github.com",
	}
}

// NewOSExecGitOps returns a GitOps implementation that shells out to the
// git binary via os/exec. Zero-arg: the bot identity is constant via
// DefaultBotIdentity().
func NewOSExecGitOps() GitOps {
	return &osExecGitOps{}
}

type osExecGitOps struct{}

// proxyEnvKeys are the proxy variables passed through to network subprocesses
// when set. Both spellings are listed because curl (git's HTTP transport)
// reads the lowercase form first and some environments set only one of them.
var proxyEnvKeys = []string{
	"HTTPS_PROXY",
	"https_proxy",
	"HTTP_PROXY",
	"http_proxy",
	"NO_PROXY",
	"no_proxy",
}

// ProxyEnv returns the KEY=value entries for every proxy variable in
// proxyEnvKeys that is set in the current process. Subprocesses that run with
// an explicit env allowlist (git, gh) append it; without it they connect
// directly and are refused in a proxy-only namespace.
func ProxyEnv() []string {
	env := make([]string, 0, len(proxyEnvKeys))
	for _, key := range proxyEnvKeys {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}

// cmdEnv returns the env allowlist for git subprocesses: HOME (for ~/.gitconfig
// fallback) + PATH (to resolve git) + the set proxy variables (ProxyEnv).
// Strict allowlist prevents pod-level secrets from leaking — never widen this
// to os.Environ(). Mirrors github-releaser-agent's osExecGitOps.cmdEnv.
func (g *osExecGitOps) cmdEnv() []string {
	proxyEnv := ProxyEnv()
	env := make([]string, 0, 2+len(proxyEnv))
	env = append(env,
		"HOME="+os.Getenv("HOME"),
		"PATH="+os.Getenv("PATH"),
	)
	return append(env, proxyEnv...)
}

func (g *osExecGitOps) CloneAtRef(ctx context.Context, cloneURL, ref, workdir string) error {
	// git clone <cloneURL> <workdir> — FULL clone (no --depth): the trigger
	// ref is an arbitrary commit SHA that a shallow default-branch clone may
	// not contain, and ai_review needs origin/<default> for the CHANGELOG
	// comparison plus rev-list history.
	// #nosec G204 -- cloneURL constructed in caller from validated frontmatter; workdir is os.TempDir-rooted
	cmd := exec.CommandContext(ctx, "git", "clone", cloneURL, workdir)
	cmd.Env = g.cmdEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return errors.Errorf(ctx, "git clone: %s", redactToken(strings.TrimSpace(stderr.String())))
	}

	// git -C <workdir> checkout <ref> — ref may be a SHA (detached HEAD) or
	// a branch name (DWIM creates a local tracking branch from origin/<ref>).
	// #nosec G204 -- workdir is os.TempDir-rooted; ref comes from validated frontmatter / deterministic branch name
	checkout := exec.CommandContext(ctx, "git", "-C", workdir, "checkout", ref)
	checkout.Env = g.cmdEnv()
	var checkoutStderr bytes.Buffer
	checkout.Stderr = &checkoutStderr
	if err := checkout.Run(); err != nil {
		return errors.Errorf(
			ctx,
			"git checkout %s: %s",
			ref,
			redactToken(strings.TrimSpace(checkoutStderr.String())),
		)
	}
	glog.V(2).Infof("git clone+checkout succeeded: ref=%s workdir=%s", ref, workdir)
	return nil
}

func (g *osExecGitOps) SwitchNewBranch(ctx context.Context, workdir, branch string) error {
	// git -C <workdir> switch -c <branch>
	// #nosec G204 -- workdir is os.TempDir-rooted; branch is the deterministic fix/update-go-<sha:7> name
	cmd := exec.CommandContext(ctx, "git", "-C", workdir, "switch", "-c", branch)
	cmd.Env = g.cmdEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return errors.Errorf(
			ctx,
			"git switch -c %s: %s",
			branch,
			strings.TrimSpace(stderr.String()),
		)
	}
	return nil
}

// ResolveDefaultBranch returns the remote's default branch name and the
// commit SHA at its tip, using `git ls-remote --symref <cloneURL> HEAD`. The
// first output line is the symref `ref: refs/heads/<branch>\tHEAD`; the second
// is the SHA. The branch name is returned without the refs/heads/ prefix so
// callers can use it directly as the PR base and as the `origin/<default>`
// comparison ref. Any default branch is accepted — a repo whose default is
// `main` must update exactly as one whose default is `master`.
func (g *osExecGitOps) ResolveDefaultBranch(
	ctx context.Context,
	cloneURL string,
) (branch, headSHA string, err error) {
	// #nosec G204 -- cloneURL is authed by caller from validated frontmatter
	cmd := exec.CommandContext(ctx, "git", "ls-remote", "--symref", cloneURL, "HEAD")
	cmd.Env = g.cmdEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", "", errors.Errorf(
			ctx,
			"git ls-remote --symref HEAD: %s",
			redactToken(strings.TrimSpace(stderr.String())),
		)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[0], "ref: ") {
		return "", "", errors.Errorf(
			ctx,
			"git ls-remote --symref HEAD: no default-branch symref in %q",
			string(out),
		)
	}
	defaultRef := strings.Fields(lines[0])[1]
	branch = strings.TrimPrefix(defaultRef, "refs/heads/")
	if branch == "" || branch == defaultRef {
		return "", "", errors.Errorf(
			ctx,
			"git ls-remote --symref HEAD: unexpected default-branch ref %q",
			defaultRef,
		)
	}
	shaFields := strings.Fields(lines[1])
	if len(shaFields) == 0 {
		return "", "", errors.Errorf(
			ctx,
			"git ls-remote --symref HEAD: no SHA for default branch in %q",
			string(out),
		)
	}
	sha := shaFields[0]
	glog.V(2).Infof(
		"git ls-remote --symref HEAD: default=%s head=%s",
		defaultRef,
		sha,
	)
	return branch, sha, nil
}

// ChangedFiles returns all uncommitted repo-relative paths via
// `git status --porcelain` (staged + unstaged + untracked).
func (g *osExecGitOps) ChangedFiles(ctx context.Context, workdir string) ([]string, error) {
	// git -C <workdir> status --porcelain
	// #nosec G204 -- workdir is os.TempDir-rooted; all other args are constants
	out, err := exec.CommandContext(ctx, "git", "-C", workdir, "status", "--porcelain").Output()
	if err != nil {
		return nil, errors.Wrap(ctx, err, "git status --porcelain")
	}
	var files []string
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if len(line) < 4 {
			continue
		}
		// Porcelain format: XY <path> (or XY <old> -> <new> for renames).
		status := line[:2]
		path := strings.TrimSpace(line[3:])
		if idx := strings.Index(path, " -> "); idx >= 0 {
			path = path[idx+4:]
		}
		path = strings.Trim(path, `"`)
		if path == "" {
			continue
		}
		if status == "??" && !isCommittableUntracked(path) {
			// An untracked build artifact at the repo root (a repo with no
			// .gitignore) must never enter the commit: it makes the PR
			// unreviewable and bloats the repo. Only files the update
			// legitimately creates may be committed untracked.
			glog.V(2).Infof("git status --porcelain: skipping untracked artifact %q", path)
			continue
		}
		files = append(files, path)
	}
	glog.V(2).Infof("git status --porcelain: files=%v", files)
	return files, nil
}

// isCommittableUntracked reports whether an untracked path is a file the
// update legitimately creates and must commit. Everything else untracked
// (notably a built binary at the repo root) is excluded from the commit set.
func isCommittableUntracked(path string) bool {
	switch path {
	case "CHANGELOG.md", "go.mod", "go.sum":
		return true
	default:
		return false
	}
}

func (g *osExecGitOps) Commit(
	ctx context.Context,
	workdir, message string,
	paths ...string,
) (string, error) {
	// git -C <workdir> add -- <paths...> — explicit pathspec only, never -A.
	if len(paths) > 0 {
		addArgs := append([]string{"-C", workdir, "add", "--"}, paths...)
		// #nosec G204 -- workdir is os.TempDir-rooted; paths come from the execution step's changed-files guard
		if out, err := exec.CommandContext(ctx, "git", addArgs...).CombinedOutput(); err != nil {
			return "", errors.Errorf(ctx, "git add: %s", strings.TrimSpace(string(out)))
		}
	}

	// git -C <workdir> -c user.name=<name> -c user.email=<email> commit -m <message>
	id := DefaultBotIdentity()
	commitArgs := []string{
		"-C", workdir,
		"-c", "user.name=" + id.Name,
		"-c", "user.email=" + id.Email,
		"commit",
		"-m", message,
	}
	// #nosec G204 -- workdir is os.TempDir-rooted; identity is the bot constant; message comes from execution step
	if out, err := exec.CommandContext(ctx, "git", commitArgs...).CombinedOutput(); err != nil {
		return "", errors.Errorf(ctx, "git commit: %s", strings.TrimSpace(string(out)))
	}

	// git -C <workdir> rev-parse --short HEAD → short SHA
	// #nosec G204 -- workdir is os.TempDir-rooted; args are hardcoded
	shaBytes, err := exec.CommandContext(ctx, "git", "-C", workdir, "rev-parse", "--short", "HEAD").
		Output()
	if err != nil {
		return "", errors.Wrap(ctx, err, "git rev-parse HEAD")
	}
	return strings.TrimSpace(string(shaBytes)), nil
}

// CommittedFiles returns the repo-relative paths changed by the HEAD commit.
func (g *osExecGitOps) CommittedFiles(ctx context.Context, workdir string) ([]string, error) {
	// git -C <workdir> diff-tree --no-commit-id --name-only -r HEAD
	// #nosec G204 -- workdir is os.TempDir-rooted; all other args are constants
	out, err := exec.CommandContext(
		ctx, "git", "-C", workdir, "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD",
	).Output()
	if err != nil {
		return nil, errors.Wrap(ctx, err, "git diff-tree HEAD")
	}
	var files []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			files = append(files, trimmed)
		}
	}
	glog.V(2).Infof("git diff-tree HEAD: files=%v", files)
	return files, nil
}

func (g *osExecGitOps) Push(ctx context.Context, workdir, branch string) error {
	// git -C <workdir> push --no-follow-tags origin HEAD:refs/heads/<branch>
	// --no-follow-tags is hardcoded: a local tag must NEVER reach origin
	// (versioning + tagging is the release agent's job on merge).
	// No --force / --force-with-lease — non-fast-forward maps to retry, not overwrite.
	// #nosec G204 -- workdir is os.TempDir-rooted; branch is the deterministic fix/update-go-<sha:7> name
	cmd := exec.CommandContext(
		ctx,
		"git", "-C", workdir,
		"push", "--no-follow-tags", "origin", "HEAD:refs/heads/"+branch,
	)
	cmd.Env = g.cmdEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return errors.Errorf(ctx, "git push: %s", redactToken(strings.TrimSpace(stderr.String())))
	}
	return nil
}

// LsRemoteTags returns every SHA the remote holds at a tag ref — both the
// tag-object SHA and the dereferenced ^{} commit SHA lines.
func (g *osExecGitOps) LsRemoteTags(ctx context.Context, cloneURL string) ([]string, error) {
	// git ls-remote --tags <cloneURL>
	// #nosec G204 -- cloneURL is authed by caller from validated frontmatter
	cmd := exec.CommandContext(ctx, "git", "ls-remote", "--tags", cloneURL)
	cmd.Env = g.cmdEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.Errorf(
			ctx,
			"git ls-remote --tags: %s",
			redactToken(strings.TrimSpace(stderr.String())),
		)
	}
	var shas []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			shas = append(shas, fields[0])
		}
	}
	glog.V(2).Infof("git ls-remote --tags: %d tag shas", len(shas))
	return shas, nil
}

// RemoteBranchSHA returns the commit SHA the remote holds at branch, or ""
// when the branch does not exist there. The execution step uses it to detect a
// branch a prior run pushed before crashing ahead of PR creation.
func (g *osExecGitOps) RemoteBranchSHA(
	ctx context.Context,
	cloneURL, branch string,
) (string, error) {
	// git ls-remote --heads <cloneURL> refs/heads/<branch>
	// #nosec G204 -- cloneURL is authed by caller from validated frontmatter; branch is the deterministic fix/update-go-<sha:7> name
	cmd := exec.CommandContext(ctx, "git", "ls-remote", "--heads", cloneURL, "refs/heads/"+branch)
	cmd.Env = g.cmdEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		// Never include the raw cloneURL: it carries the token.
		return "", errors.Errorf(
			ctx,
			"git ls-remote --heads %s: %s",
			branch,
			redactToken(strings.TrimSpace(stderr.String())),
		)
	}
	sha := ""
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		// Exact ref match: ls-remote matches patterns by suffix, so a
		// `refs/heads/foo` query could also return `refs/heads/bar/foo`.
		if len(fields) >= 2 && fields[1] == "refs/heads/"+branch {
			sha = fields[0]
			break
		}
	}
	glog.V(2).Infof("git ls-remote --heads %s: sha=%q", branch, sha)
	return sha, nil
}

// RevList returns the commit SHAs on HEAD that are not reachable from base.
func (g *osExecGitOps) RevList(ctx context.Context, workdir, base string) ([]string, error) {
	// git -C <workdir> rev-list <base>..HEAD
	// #nosec G204 -- workdir is os.TempDir-rooted; base comes from validated frontmatter ref
	out, err := exec.CommandContext(ctx, "git", "-C", workdir, "rev-list", base+"..HEAD").Output()
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "git rev-list %s..HEAD", base)
	}
	var shas []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			shas = append(shas, trimmed)
		}
	}
	return shas, nil
}

// CommitSubjects returns the non-merge commit subjects of the PR's branch: the
// commits on HEAD that are not reachable from base (git log --no-merges
// --format=%s <base>..HEAD). When the branch is already MERGED, its commits
// are reachable from base through the merge commit, so that range is empty;
// the PR's commits are then the second-parent side of the merge that brought
// HEAD into base (<merge>^1..<merge>^2).
func (g *osExecGitOps) CommitSubjects(
	ctx context.Context,
	workdir, base string,
) ([]string, error) {
	subjects, err := g.logSubjects(ctx, workdir, base+"..HEAD")
	if err != nil {
		return nil, err
	}
	if len(subjects) > 0 {
		return subjects, nil
	}
	merge, err := g.mergeCommitFor(ctx, workdir, base)
	if err != nil {
		return nil, err
	}
	if merge == "" {
		return subjects, nil
	}
	subjects, err = g.logSubjects(ctx, workdir, merge+"^1.."+merge+"^2")
	if err != nil {
		return nil, err
	}
	glog.V(2).Infof(
		"git log %s^1..%s^2 (merged branch): %d commit subjects",
		merge, merge, len(subjects),
	)
	return subjects, nil
}

// logSubjects runs git log --no-merges --format=%s <rangeSpec> and returns the
// non-empty subject lines.
func (g *osExecGitOps) logSubjects(
	ctx context.Context,
	workdir, rangeSpec string,
) ([]string, error) {
	// git -C <workdir> log --no-merges --format=%s <rangeSpec>
	// #nosec G204 -- workdir is os.TempDir-rooted; rangeSpec is built from origin/<default> or a resolved merge SHA
	cmd := exec.CommandContext(
		ctx, "git", "-C", workdir, "log", "--no-merges", "--format=%s", rangeSpec,
	)
	cmd.Env = g.cmdEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.Errorf(
			ctx,
			"git log %s: %s",
			rangeSpec,
			strings.TrimSpace(stderr.String()),
		)
	}
	var subjects []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		select {
		case <-ctx.Done():
			return nil, errors.Wrap(ctx, ctx.Err(), "git log commit subjects cancelled")
		default:
		}
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			subjects = append(subjects, trimmed)
		}
	}
	glog.V(2).Infof("git log %s: %d commit subjects", rangeSpec, len(subjects))
	return subjects, nil
}

// mergeCommitFor returns the merge commit on base that brought HEAD into base
// (git log --merges --ancestry-path --format=%H HEAD..base, oldest match), or
// "" when HEAD is not merged into base.
func (g *osExecGitOps) mergeCommitFor(
	ctx context.Context,
	workdir, base string,
) (string, error) {
	// git -C <workdir> log --merges --ancestry-path --format=%H HEAD..base
	// #nosec G204 -- workdir is os.TempDir-rooted; base is the review step's origin/<default>
	cmd := exec.CommandContext(
		ctx, "git", "-C", workdir, "log", "--merges", "--ancestry-path", "--format=%H",
		"HEAD.."+base,
	)
	cmd.Env = g.cmdEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", errors.Errorf(
			ctx,
			"git log --merges HEAD..%s: %s",
			base,
			strings.TrimSpace(stderr.String()),
		)
	}
	var merges []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		select {
		case <-ctx.Done():
			return "", errors.Wrap(ctx, ctx.Err(), "git log merge lookup cancelled")
		default:
		}
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			merges = append(merges, trimmed)
		}
	}
	if len(merges) == 0 {
		return "", nil
	}
	return merges[len(merges)-1], nil
}

// ShowFile returns the content of path at the given ref.
func (g *osExecGitOps) ShowFile(
	ctx context.Context,
	workdir, ref, path string,
) ([]byte, error) {
	// git -C <workdir> show <ref>:<path>
	// #nosec G204 -- workdir is os.TempDir-rooted; ref/path come from the review step's constants
	cmd := exec.CommandContext(ctx, "git", "-C", workdir, "show", ref+":"+path)
	cmd.Env = g.cmdEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.Errorf(
			ctx,
			"git show %s:%s: %s",
			ref, path, strings.TrimSpace(stderr.String()),
		)
	}
	return out, nil
}

// FileExistsAtRef reports whether path exists at ref.
func (g *osExecGitOps) FileExistsAtRef(
	ctx context.Context,
	workdir, ref, path string,
) (bool, error) {
	// git -C <workdir> cat-file -e <ref>:<path>
	// #nosec G204 -- workdir is os.TempDir-rooted; ref/path come from the review step's constants
	cmd := exec.CommandContext(ctx, "git", "-C", workdir, "cat-file", "-e", ref+":"+path)
	cmd.Env = g.cmdEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if stderrors.As(err, &exitErr) {
			// `git cat-file -e` exits 0 when the object is present and 128
			// when it is absent. 128 is also git's code for a broken ref or a
			// non-repo, so only the absence-shaped message may be read as
			// "no" — mapping every 128 would turn a corrupt ref into "no
			// CHANGELOG" and silently skip the base line.
			code := exitErr.ExitCode()
			if code == 1 || (code == 128 && isAbsentPathMessage(stderr.String())) {
				glog.V(2).Infof("git cat-file -e %s:%s: absent", ref, path)
				return false, nil
			}
		}
		return false, errors.Errorf(
			ctx,
			"git cat-file -e %s:%s: %s",
			ref, path, strings.TrimSpace(stderr.String()),
		)
	}
	glog.V(2).Infof("git cat-file -e %s:%s: present", ref, path)
	return true, nil
}

// isAbsentPathMessage reports whether git's stderr describes a path that is
// missing at the given ref, as opposed to a broken ref or a directory that is
// not a repo. Both shapes appear across git versions:
//
//	fatal: path 'X' does not exist in 'REF'
//	fatal: path 'X' exists on disk, but not in 'REF'
func isAbsentPathMessage(stderr string) bool {
	return strings.Contains(stderr, "does not exist in") ||
		strings.Contains(stderr, "exists on disk, but not in")
}

// redactToken strips x-access-token:<TOK>@ patterns from stderr to prevent
// GH_TOKEN from landing in error logs. Git can echo the URL with embedded
// credentials on auth/clone failures. Apply to ALL stderr that involves the
// authed URL before it gets wrapped into errors.
func redactToken(s string) string {
	return tokenURLRegexp.ReplaceAllString(s, "x-access-token:[REDACTED]@")
}

// RedactToken exposes the unexported redactToken helper for callers outside
// this package that need to log wrapped err.Error() strings through the same
// redaction. Behavior is identical to redactToken.
func RedactToken(s string) string {
	return redactToken(s)
}

// tokenURLRegexp is compiled once at package init so the hot path does not
// recompile per call.
var tokenURLRegexp = regexp.MustCompile(`x-access-token:[^@\s]+@`)
