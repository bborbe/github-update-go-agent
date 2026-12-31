// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/golang/glog"
)

// ghAttemptFunc runs one gh invocation and returns its output plus error.
// Output() callers get stdout only; the exec error still carries stderr.
type ghAttemptFunc func(ctx context.Context) ([]byte, error)

// ghRetrySleepFunc waits d, returning ctx.Err() early when ctx is done.
type ghRetrySleepFunc func(ctx context.Context, d time.Duration) error

// ghRateLimitSignals are the case-insensitive substrings gh prints when
// GitHub rejected a call for a rate limit — primary quota exhaustion,
// secondary/abuse limit, or a bare HTTP 429. Ordinary failures (404, 403
// permission errors, missing repo) match none of them and are not retried.
var ghRateLimitSignals = []string{
	"api rate limit exceeded",
	"secondary rate limit",
	"abuse detection",
	"too many requests",
	"http 429",
}

// ghRetryAfterPattern matches the wait GitHub reports as "retry after <d>"
// or "Retry-After: <d>", where <d> is a Go duration ("30s") or a whole
// number of seconds ("30").
var ghRetryAfterPattern = regexp.MustCompile(
	`(?i)retry[- ]after[:= ]+([0-9]+(?:\.[0-9]+)?(?:ns|us|µs|ms|s|m|h)|[0-9]+)`,
)

// ghRateLimitResetPattern matches an X-RateLimit-Reset unix-seconds value
// when it appears in gh's failure output.
var ghRateLimitResetPattern = regexp.MustCompile(`(?i)x-ratelimit-reset[:= ]+([0-9]+)`)

// runGhWithRateLimitRetry runs attempt, retrying a rate-limit failure up to
// ghRetryMaxAttempts total attempts (the initial call plus the retries).
// Between attempts it waits the delay GitHub reported, capped at
// ghRetryMaxWait, or ghRetryDefaultWait when none is reported. A failure
// that is not a rate limit returns immediately with that attempt's own
// error; after the last attempt the last attempt's error is returned
// unchanged.
func runGhWithRateLimitRetry(
	ctx context.Context,
	attempt ghAttemptFunc,
	sleep ghRetrySleepFunc,
	now func() time.Time,
) ([]byte, error) {
	var (
		out []byte
		err error
	)
	for retry := 0; retry < ghRetryMaxAttempts; retry++ {
		out, err = attempt(ctx)
		if err == nil {
			if retry > 0 {
				glog.V(0).Infof("gh retry succeeded attempt=%d", retry)
			}
			return out, nil
		}
		if !isGhRateLimitFailure(out, err) {
			return out, err
		}
		if retry == ghRetryMaxAttempts-1 {
			break
		}
		wait := ghRetryWait(ghFailureText(out, err), now())
		glog.V(0).Infof("gh retry attempt=%d wait=%s", retry+1, wait)
		if sleepErr := sleep(ctx, wait); sleepErr != nil {
			return out, sleepErr
		}
	}
	return out, err
}

// ghRetryWait returns the wait between attempts: the delay GitHub reported,
// capped at ghRetryMaxWait, or ghRetryDefaultWait when the failure reports
// no wait or a non-positive one.
func ghRetryWait(failureText string, now time.Time) time.Duration {
	wait, ok := ghRateLimitWait(failureText, now)
	if !ok || wait <= 0 {
		return ghRetryDefaultWait
	}
	if wait > ghRetryMaxWait {
		return ghRetryMaxWait
	}
	return wait
}

// isGhRateLimitFailure reports whether err is a failed gh invocation whose
// output carries a GitHub rate-limit signal. A nil error is never a failure.
func isGhRateLimitFailure(out []byte, err error) bool {
	if err == nil {
		return false
	}
	text := ghFailureText(out, err)
	for _, signal := range ghRateLimitSignals {
		if strings.Contains(text, signal) {
			return true
		}
	}
	return false
}

// ghFailureText combines a command's captured output with the stderr Go keeps
// on an *exec.ExitError for Output() calls, lowercased for signal matching.
func ghFailureText(out []byte, err error) string {
	var b strings.Builder
	b.WriteString(strings.ToLower(string(out)))
	var exitErr *exec.ExitError
	if stderrors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
		b.WriteString("\n")
		b.WriteString(strings.ToLower(string(exitErr.Stderr)))
	}
	return b.String()
}

// ghRateLimitWait returns the wait GitHub reported in output, when one is
// available: a Retry-After duration or second count, else the
// X-RateLimit-Reset delta from now. ok is false when neither parses.
func ghRateLimitWait(output string, now time.Time) (time.Duration, bool) {
	text := strings.ToLower(output)
	if m := ghRetryAfterPattern.FindStringSubmatch(text); m != nil {
		if d, ok := parseGhWaitValue(m[1]); ok {
			return d, true
		}
	}
	if m := ghRateLimitResetPattern.FindStringSubmatch(text); m != nil {
		if unix, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			return time.Unix(unix, 0).Sub(now), true
		}
	}
	return 0, false
}

// parseGhWaitValue parses a Go duration ("30s") or a whole-second count
// ("30") into a duration.
func parseGhWaitValue(v string) (time.Duration, bool) {
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		return time.Duration(secs) * time.Second, true
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, false
	}
	return d, true
}

// ghSleepWithContext waits d, returning ctx.Err() early when ctx is done.
func ghSleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
