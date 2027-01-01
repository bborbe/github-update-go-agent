// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapimetrics_test

import (
	"context"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/bborbe/github-update-go-agent/pkg/githubapimetrics"
)

const pushgatewayMetrics = `# HELP github_api_calls_total Total number of GitHub API calls by bucket and outcome
# TYPE github_api_calls_total counter
github_api_calls_total{agent="github-update-go-agent",bucket="core",cluster="nuke-prod",credential="4355244",instance="",job="agent_job_github_fleet_scan",outcome="success",service="github-fleet-scan",task_type="github-fleet-scan"} 492
github_api_calls_total{agent="github-update-go-agent",bucket="core",cluster="nuke-prod",credential="4355244",instance="",job="agent_job_github_fleet_scan",outcome="error",service="github-fleet-scan",task_type="github-fleet-scan"} 176
github_api_calls_total{agent="github-update-go-agent",bucket="core",cluster="nuke-prod",credential="4355244",instance="",job="agent_job_github_fleet_scan",outcome="success",service="github-fleet-scan",task_type="other-task"} 7
github_api_calls_total{agent="other-agent",bucket="core",cluster="nuke-prod",credential="999",instance="",job="agent_job_github_fleet_scan",outcome="success",service="github-fleet-scan",task_type="github-fleet-scan"} 50
# HELP github_api_rate_limited_total Total number of GitHub API rate-limited responses by bucket and class
# TYPE github_api_rate_limited_total counter
github_api_rate_limited_total{agent="github-update-go-agent",bucket="core",class="unclassified",cluster="nuke-prod",credential="4355244",instance="",job="agent_job_github_fleet_scan",service="github-fleet-scan",task_type="github-fleet-scan"} 4
# HELP push_time_seconds Last Unix time when changing this group in the Push Gateway was performed
# TYPE push_time_seconds gauge
push_time_seconds{instance="",job="agent_job_github_fleet_scan"} 1.798682262e+09
`

func groupMatch() map[string]string {
	return map[string]string{
		"job":       "agent_job_github_fleet_scan",
		"agent":     "github-update-go-agent",
		"task_type": "github-fleet-scan",
	}
}

var _ = Describe("Previous counter accumulation", func() {
	It("reads only the previous values pushed under the matching group", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.URL.Path).To(Equal("/metrics"))
			_, _ = w.Write([]byte(pushgatewayMetrics))
		}))
		DeferCleanup(srv.Close)

		previous, err := githubapimetrics.ReadPreviousCounters(
			context.Background(), srv.Client(), srv.URL, groupMatch(),
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(previous.Calls).To(ConsistOf(
			githubapimetrics.CounterValue{Bucket: "core", Outcome: "success", Value: 492},
			githubapimetrics.CounterValue{Bucket: "core", Outcome: "error", Value: 176},
		))
		Expect(previous.RateLimited).To(ConsistOf(
			githubapimetrics.CounterValue{Bucket: "core", Class: "unclassified", Value: 4},
		))
	})

	It("adds the previous values to this run's counters so the next push is cumulative", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(pushgatewayMetrics))
		}))
		DeferCleanup(srv.Close)

		reg := prometheus.NewRegistry()
		rec := githubapimetrics.New(reg, "github-fleet-scan", "test-accum", "test-cluster")
		rec.IncCall("core", "success")
		rec.IncCall("core", "success")
		rec.IncCall("core", "error")
		rec.IncRateLimited("core", "unclassified")

		Expect(githubapimetrics.AccumulatePreviousCounters(
			context.Background(), srv.Client(), srv.URL, groupMatch(), rec,
		)).To(Succeed())

		Expect(
			callsValue(reg, "github-fleet-scan", "test-accum", "core", "success"),
		).To(Equal(494.0))
		Expect(callsValue(reg, "github-fleet-scan", "test-accum", "core", "error")).To(Equal(177.0))
		Expect(
			rateLimitedValue(reg, "github-fleet-scan", "test-accum", "core", "unclassified"),
		).To(Equal(5.0))
	})

	It("returns an error when the pushgateway answers non-200", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		DeferCleanup(srv.Close)

		reg := prometheus.NewRegistry()
		rec := githubapimetrics.New(reg, "github-fleet-scan", "test-accum", "test-cluster")

		err := githubapimetrics.AccumulatePreviousCounters(
			context.Background(), srv.Client(), srv.URL, groupMatch(), rec,
		)
		Expect(err).To(HaveOccurred())
		Expect(callsValue(reg, "github-fleet-scan", "test-accum", "core", "success")).To(Equal(0.0))
	})

	It("returns an error when the pushgateway is unreachable", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
		url := srv.URL
		srv.Close()

		reg := prometheus.NewRegistry()
		rec := githubapimetrics.New(reg, "github-fleet-scan", "test-accum", "test-cluster")

		err := githubapimetrics.AccumulatePreviousCounters(
			context.Background(), nil, url, groupMatch(), rec,
		)
		Expect(err).To(HaveOccurred())
	})
})
