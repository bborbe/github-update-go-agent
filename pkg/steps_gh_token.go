// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	agentlib "github.com/bborbe/agent"
	"github.com/bborbe/errors"
)

// rateLimitURL is the GitHub endpoint used to verify the token. The
// rate_limit endpoint itself does NOT count against the rate limit
// (per GitHub docs), so this preflight is free.
const rateLimitURL = "https://api.github.com/rate_limit"

// authenticatedLimitFloor is the minimum rate-limit a healthy token returns.
// Anonymous = 60/hr; authenticated >= 5000/hr. Below this floor the token is
// degraded (revoked, scope-stripped, or unauthenticated).
const authenticatedLimitFloor = 1000

// remainingFloor is the minimum quota the agent must have before doing work.
// Below this, the agent retries (failed) instead of starting work that would
// inevitably 429.
const remainingFloor = 10

// ghTokenCheckStep verifies GH_TOKEN before the phase runs:
//   - empty token   → needs_input — no credential configured
//   - 401           → needs_input — token bad
//   - <1000/hr      → needs_input — token degraded to anonymous
//   - <10 remaining → failed (retryable, controller re-triggers after backoff)
//   - network err   → failed (retryable)
//   - healthy       → done + ContinueToNext (the next step runs)
type ghTokenCheckStep struct {
	token   string
	httpURL string // overridable for tests
	client  *http.Client
}

// NewGHTokenCheckStep constructs the preflight step. ghToken is the resolved
// token from startup auth (passed by main → factory). Empty means the step
// fails fast on the first run.
func NewGHTokenCheckStep(ghToken string) agentlib.Step {
	return newGHTokenCheckStep(ghToken, rateLimitURLFromEnv())
}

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

// newGHTokenCheckStep is the concrete constructor — exposed for tests
// (export_test.go) so they can inject a custom URL pointing at httptest.
func newGHTokenCheckStep(ghToken, httpURL string) *ghTokenCheckStep {
	return &ghTokenCheckStep{
		token:   ghToken,
		httpURL: httpURL,
		client: &http.Client{
			Timeout:   10 * time.Second,
			Transport: retryTransportFor(httpURL),
		},
	}
}

// Name implements agentlib.Step.
func (s *ghTokenCheckStep) Name() string { return "verify-gh-token" }

// ShouldRun always returns true — the check is cheap and the same token can
// become invalid mid-pipeline (revoked between phases).
func (s *ghTokenCheckStep) ShouldRun(_ context.Context, _ *agentlib.Markdown) (bool, error) {
	return true, nil
}

// Run probes /rate_limit and returns Done+ContinueToNext on a healthy token,
// or a failure result on any degradation.
func (s *ghTokenCheckStep) Run(
	ctx context.Context,
	_ *agentlib.Markdown,
) (*agentlib.Result, error) {
	if s.token == "" {
		return ghTokenNeedsInput("GH_TOKEN not set — agent cannot clone or open PRs"), nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.httpURL, nil)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "build rate_limit request")
	}
	req.Header.Set("Authorization", "token "+s.token)

	resp, err := s.client.Do(req)
	if err != nil {
		return ghTokenFailed(fmt.Sprintf("GH rate_limit request failed (network): %v", err)), nil
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode == http.StatusUnauthorized {
		return ghTokenNeedsInput(fmt.Sprintf(
			"GH credentials unauthorized (HTTP 401) — rotate the token: %s",
			truncate(string(body)),
		)), nil
	}
	if resp.StatusCode != http.StatusOK {
		return ghTokenFailed(fmt.Sprintf(
			"GH rate_limit returned HTTP %d: %s",
			resp.StatusCode, truncate(string(body)),
		)), nil
	}

	var rl struct {
		Resources struct {
			Core struct {
				Limit     int `json:"limit"`
				Remaining int `json:"remaining"`
			} `json:"core"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(body, &rl); err != nil {
		return ghTokenFailed(fmt.Sprintf("GH rate_limit response unparseable: %v", err)), nil
	}

	if rl.Resources.Core.Limit < authenticatedLimitFloor {
		return ghTokenNeedsInput(fmt.Sprintf(
			"GH credentials authenticate as anonymous (limit=%d/hr, expected >=%d) — token revoked or scope-stripped",
			rl.Resources.Core.Limit,
			authenticatedLimitFloor,
		)), nil
	}

	if rl.Resources.Core.Remaining < remainingFloor {
		return ghTokenFailed(fmt.Sprintf(
			"GH rate limit nearly exhausted (%d/%d remaining) — retry after reset",
			rl.Resources.Core.Remaining, rl.Resources.Core.Limit,
		)), nil
	}

	return &agentlib.Result{
		Status:         agentlib.AgentStatusDone,
		ContinueToNext: true,
	}, nil
}

// ghPreflightStepLabel labels every failure this preflight emits. The
// controller renders the agent's Message verbatim into the task's ## Failure
// entry, so without the label a reader learns the condition but not which
// step produced it. Named to avoid gosec G101's credential heuristic, which
// flags any const whose name contains "token".
const ghPreflightStepLabel = "gh_token preflight"

// ghTokenNeedsInput and ghTokenFailed label this preflight's escalations.
// needsInput/failed are package-wide helpers shared with the planning and
// build-fix steps, so the label is applied here rather than inside them.
func ghTokenNeedsInput(msg string) *agentlib.Result {
	return needsInput(ghPreflightStepLabel + ": " + msg)
}

func ghTokenFailed(msg string) *agentlib.Result {
	return failed(ghPreflightStepLabel + ": " + msg)
}

// needsInput builds the escalation Result shape: the agent emits the status
// + message only — the CONTROLLER owns the envelope (clears assignee, sets
// previous_assignee, appends ## Failure). Steps never write those.
func needsInput(msg string) *agentlib.Result {
	return &agentlib.Result{
		Status:  agentlib.AgentStatusNeedsInput,
		Message: msg,
	}
}

// failed builds the retryable-failure Result shape (message only; controller
// owns retry policy and the failure envelope).
func failed(msg string) *agentlib.Result {
	return &agentlib.Result{
		Status:  agentlib.AgentStatusFailed,
		Message: msg,
	}
}

// truncateMaxLen bounds the response-body substring included in escalation /
// error messages — limits both exposure and log noise from a large or
// hostile body.
const truncateMaxLen = 200

func truncate(s string) string {
	if len(s) <= truncateMaxLen {
		return s
	}
	return s[:truncateMaxLen] + "..."
}
