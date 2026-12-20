// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"io"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/push"

	"github.com/bborbe/github-update-go-agent/pkg/githubapimetrics"
)

var _ = Describe("newPusher", func() {
	type pushedRequest struct {
		path string
		body string
	}

	It(
		"pushes the github_api_* counters under a per-lane job name without a grouping-label collision",
		func() {
			got := make(chan pushedRequest, 1)
			srv := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					got <- pushedRequest{path: r.URL.Path, body: string(body)}
					w.WriteHeader(http.StatusOK)
				}),
			)
			DeferCleanup(srv.Close)

			registry := prometheus.NewRegistry()
			githubapimetrics.Set(
				githubapimetrics.New(registry, "github-fleet-scan", "4355227", "nuke-dev"),
			)

			pusher := newPusher(srv.URL, "github-fleet-scan", "github-fleet-scan", registry)
			Expect(pusher.Push()).To(Succeed())

			var req pushedRequest
			Eventually(got).Should(Receive(&req))
			Expect(req.path).To(ContainSubstring("/metrics/job/agent_job_github_fleet_scan"))
			Expect(req.path).To(ContainSubstring("/agent/github-update-go-agent"))
			Expect(req.path).To(ContainSubstring("/task_type/github-fleet-scan"))
			Expect(req.body).To(ContainSubstring("github_api_calls_total"))
			Expect(req.body).To(ContainSubstring("github-fleet-scan"))
			Expect(req.body).To(ContainSubstring("4355227"))
		},
	)

	It("fails when a grouping label collides with a counter label", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		DeferCleanup(srv.Close)

		registry := prometheus.NewRegistry()
		githubapimetrics.Set(
			githubapimetrics.New(registry, "github-fleet-scan", "4355227", "nuke-dev"),
		)

		// The pre-fix shape: a `service` grouping label collides with the
		// counter's own `service` label and the client refuses the whole push.
		pusher := push.New(srv.URL, "agent_job_github_update_go_agent").
			Grouping("service", "github-fleet-scan").
			Collector(registry)
		Expect(
			pusher.Push(),
		).To(MatchError(ContainSubstring("already contains grouping label service")))
	})
})
