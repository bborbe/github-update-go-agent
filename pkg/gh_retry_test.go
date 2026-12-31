// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"context"
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	libtime "github.com/bborbe/time"

	pkg "github.com/bborbe/github-update-go-agent/pkg"
)

// rateLimitFailure is a gh failure carrying GitHub's primary rate-limit
// message and a reported wait, as gh prints it on stderr.
func rateLimitFailure(wait string) ([]byte, error) {
	out := []byte("HTTP 403: API rate limit exceeded for 1.2.3.4. (retry after " + wait + ")")
	return out, stderrors.New("exit status 1")
}

// fixedNow returns a fixed clock for the reset-delta arithmetic.
func fixedNow() time.Time {
	return time.Unix(1_700_000_000, 0)
}

var _ = Describe("gh CLI rate-limit retry", func() {
	It("names the bounded attempt count and wait cap", func() {
		Expect(pkg.GhRetryMaxAttempts).To(Equal(3))
		Expect(pkg.GhRetryMaxWait).To(Equal(30 * time.Second))
	})

	It("retries a rate-limited gh failure and returns the retry's output", func() {
		attempts := 0
		var sleeps []time.Duration
		out, err := pkg.RunGhWithRateLimitRetry(
			context.Background(),
			func(context.Context) ([]byte, error) {
				attempts++
				if attempts == 1 {
					return rateLimitFailure("2s")
				}
				return []byte("[]"), nil
			},
			func(_ context.Context, d time.Duration) error {
				sleeps = append(sleeps, d)
				return nil
			},
			fixedNow,
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(Equal("[]"))
		Expect(attempts).To(Equal(2))
		Expect(sleeps).To(Equal([]time.Duration{2 * time.Second}))
	})

	It("gives two different waits for two different reported wait times", func() {
		sleepFor := func(reported string) time.Duration {
			attempts := 0
			var sleeps []time.Duration
			_, err := pkg.RunGhWithRateLimitRetry(
				context.Background(),
				func(context.Context) ([]byte, error) {
					attempts++
					if attempts == 1 {
						return rateLimitFailure(reported)
					}
					return []byte("ok"), nil
				},
				func(_ context.Context, d time.Duration) error {
					sleeps = append(sleeps, d)
					return nil
				},
				fixedNow,
			)
			Expect(err).NotTo(HaveOccurred())
			Expect(sleeps).To(HaveLen(1))
			return sleeps[0]
		}
		Expect(sleepFor("2s")).To(Equal(2 * time.Second))
		Expect(sleepFor("7s")).To(Equal(7 * time.Second))
	})

	It("never waits longer than ghRetryMaxWait", func() {
		var sleeps []time.Duration
		attempts := 0
		_, err := pkg.RunGhWithRateLimitRetry(
			context.Background(),
			func(context.Context) ([]byte, error) {
				attempts++
				if attempts == 1 {
					return rateLimitFailure("10m")
				}
				return []byte("ok"), nil
			},
			func(_ context.Context, d time.Duration) error {
				sleeps = append(sleeps, d)
				return nil
			},
			fixedNow,
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(sleeps).To(Equal([]time.Duration{pkg.GhRetryMaxWait}))
	})

	It("caps an X-RateLimit-Reset delta at ghRetryMaxWait", func() {
		now := fixedNow()
		output := fmt.Sprintf(
			"HTTP 403: API rate limit exceeded (X-RateLimit-Reset: %d)",
			now.Add(time.Hour).Unix(),
		)
		wait, ok := pkg.GhRateLimitWait(output, now)
		Expect(ok).To(BeTrue())
		Expect(wait).To(Equal(time.Hour))
		var sleeps []time.Duration
		attempts := 0
		_, err := pkg.RunGhWithRateLimitRetry(
			context.Background(),
			func(context.Context) ([]byte, error) {
				attempts++
				if attempts == 1 {
					return []byte(output), stderrors.New("exit status 1")
				}
				return []byte("ok"), nil
			},
			func(_ context.Context, d time.Duration) error {
				sleeps = append(sleeps, d)
				return nil
			},
			func() time.Time { return now },
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(sleeps).To(Equal([]time.Duration{pkg.GhRetryMaxWait}))
	})

	It("uses the default wait when a rate limit reports no wait or reset time", func() {
		var sleeps []time.Duration
		attempts := 0
		_, err := pkg.RunGhWithRateLimitRetry(
			context.Background(),
			func(context.Context) ([]byte, error) {
				attempts++
				if attempts == 1 {
					return []byte("HTTP 429: Too Many Requests"), stderrors.New("exit status 1")
				}
				return []byte("ok"), nil
			},
			func(_ context.Context, d time.Duration) error {
				sleeps = append(sleeps, d)
				return nil
			},
			fixedNow,
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(sleeps).To(Equal([]time.Duration{pkg.GhRetryDefaultWait}))
	})

	It("returns the original error after ghRetryMaxAttempts attempts", func() {
		original := stderrors.New("exit status 1")
		attempts := 0
		var sleeps []time.Duration
		_, err := pkg.RunGhWithRateLimitRetry(
			context.Background(),
			func(context.Context) ([]byte, error) {
				attempts++
				out, _ := rateLimitFailure("1s")
				return out, original
			},
			func(_ context.Context, d time.Duration) error {
				sleeps = append(sleeps, d)
				return nil
			},
			fixedNow,
		)
		Expect(stderrors.Is(err, original)).To(BeTrue())
		Expect(attempts).To(Equal(pkg.GhRetryMaxAttempts))
		Expect(sleeps).To(HaveLen(pkg.GhRetryMaxAttempts - 1))
	})

	It("does not retry a failure that is not a rate limit", func() {
		original := stderrors.New("exit status 1")
		attempts := 0
		var sleeps []time.Duration
		out, err := pkg.RunGhWithRateLimitRetry(
			context.Background(),
			func(context.Context) ([]byte, error) {
				attempts++
				return []byte("HTTP 404: Not Found"), original
			},
			func(_ context.Context, d time.Duration) error {
				sleeps = append(sleeps, d)
				return nil
			},
			fixedNow,
		)
		Expect(stderrors.Is(err, original)).To(BeTrue())
		Expect(string(out)).To(Equal("HTTP 404: Not Found"))
		Expect(attempts).To(Equal(1))
		Expect(sleeps).To(BeEmpty())
	})

	It("returns ctx.Err() when the context is cancelled during the wait", func() {
		ctx, cancel := context.WithCancel(context.Background())
		attempts := 0
		_, err := pkg.RunGhWithRateLimitRetry(
			ctx,
			func(context.Context) ([]byte, error) {
				attempts++
				return rateLimitFailure("1s")
			},
			func(ctx context.Context, _ time.Duration) error {
				cancel()
				return ctx.Err()
			},
			fixedNow,
		)
		Expect(stderrors.Is(err, context.Canceled)).To(BeTrue())
		Expect(attempts).To(Equal(1))
	})

	DescribeTable("classifies gh failures",
		func(out string, want bool) {
			err := stderrors.New("exit status 1")
			Expect(pkg.IsGhRateLimitFailure([]byte(out), err)).To(Equal(want))
		},
		Entry("primary rate limit", "HTTP 403: API rate limit exceeded for 1.2.3.4.", true),
		Entry("secondary rate limit", "HTTP 403: You have exceeded a secondary rate limit.", true),
		Entry("abuse detection", "abuse detection mechanism", true),
		Entry("HTTP 429", "HTTP 429: Too Many Requests", true),
		Entry("HTTP 404", "HTTP 404: Not Found", false),
		Entry("permission error", "HTTP 403: Resource not accessible by integration", false),
		Entry("auth error", "gh auth login required", false),
	)
})

var _ = Describe("osExecGhCli rate-limit retry through the gh subprocess", func() {
	// failOnceGh installs a stub gh that fails the first matching call with a
	// rate-limit message carrying a 1ms wait, then passes later calls through.
	failOnceGh := func(failOn string) string {
		dir := GinkgoT().TempDir()
		marker := filepath.Join(dir, "failed-once")
		installFakeGh(fmt.Sprintf(`
if [ "$1 $2" = %q ] && [ ! -f %q ]; then
  touch %q
  echo "HTTP 403: API rate limit exceeded for 1.2.3.4. (retry after 1ms)" >&2
  exit 1
fi
case "$1 $2" in
  "pr create") echo 'https://github.com/o/r/pull/1' ;;
  "pr list") echo '[]' ;;
  "pr view") echo '{"state":"OPEN","isDraft":true}' ;;
  "run list") echo '[{"databaseId":7,"conclusion":"failure"}]' ;;
  "run view") echo 'log line one' ;;
  *) echo '[]' ;;
esac`, failOn, marker, marker))
		return dir
	}

	It("retries CreatePR after a rate-limited gh pr create", func() {
		dir := failOnceGh("pr create")
		url, err := pkg.NewOSExecGhCli("token", libtime.NewCurrentDateTime()).CreatePR(
			context.Background(), dir, "master", "fix/x", "title", "body",
			pkg.PRTargetDraft, "",
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(url).To(Equal("https://github.com/o/r/pull/1"))
	})

	It("retries FindOpenPRByHead after a rate-limited gh pr list", func() {
		failOnceGh("pr list")
		url, err := pkg.NewOSExecGhCli("token", libtime.NewCurrentDateTime()).FindOpenPRByHead(
			context.Background(), "o/r", "fix/x",
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(url).To(Equal(""))
	})

	It("retries ViewPR after a rate-limited gh pr view", func() {
		failOnceGh("pr view")
		state, isDraft, err := pkg.NewOSExecGhCli("token", libtime.NewCurrentDateTime()).ViewPR(
			context.Background(), "https://github.com/o/r/pull/1",
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(state).To(Equal("OPEN"))
		Expect(isDraft).To(BeTrue())
	})

	It("retries FetchFailedLogs after a rate-limited gh run list", func() {
		failOnceGh("run list")
		logs, err := pkg.NewOSExecGhCli("token", libtime.NewCurrentDateTime()).FetchFailedLogs(
			context.Background(), "o/r", "abc1234",
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(logs).To(Equal("log line one"))
	})

	It("retries FetchFailedLogs after a rate-limited gh run view", func() {
		failOnceGh("run view")
		logs, err := pkg.NewOSExecGhCli("token", libtime.NewCurrentDateTime()).FetchFailedLogs(
			context.Background(), "o/r", "abc1234",
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(logs).To(Equal("log line one"))
	})

	It("returns a non-rate-limit gh failure after one attempt", func() {
		dir := GinkgoT().TempDir()
		countFile := filepath.Join(dir, "count")
		installFakeGh(fmt.Sprintf(`
echo x >> %q
echo "HTTP 404: Not Found" >&2
exit 1`, countFile))
		_, err := pkg.NewOSExecGhCli("token", libtime.NewCurrentDateTime()).FindOpenPRByHead(
			context.Background(), "o/r", "fix/x",
		)
		Expect(err).To(HaveOccurred())
		data, readErr := os.ReadFile(countFile)
		Expect(readErr).NotTo(HaveOccurred())
		Expect(string(data)).To(Equal("x\n"))
	})
})
