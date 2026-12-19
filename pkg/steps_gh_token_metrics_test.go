// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"context"
	"net/http"
	"net/http/httptest"

	agentlib "github.com/bborbe/agent"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"

	pkg "github.com/bborbe/github-update-go-agent/pkg"
	"github.com/bborbe/github-update-go-agent/pkg/githubapimetrics"
)

var _ = Describe("GitHub API metrics token-check wiring", func() {
	It("counts the token-check request through the production constructor", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"resources":{"core":{"limit":5000,"remaining":4999}}}`))
		}))
		DeferCleanup(srv.Close)

		reg := prometheus.NewRegistry()
		githubapimetrics.Set(githubapimetrics.New(reg, "test-token", "4355227", "test-cluster"))
		DeferCleanup(func() { githubapimetrics.Set(nil) })

		step := pkg.NewGHTokenCheckStepForTest("token", srv.URL+"/rate_limit")
		result, err := step.Run(context.Background(), nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Status).To(Equal(agentlib.AgentStatusDone))

		Expect(apiCounterValue(reg, "github_api_calls_total", map[string]string{
			"service":    "test-token",
			"credential": "4355227",
			"bucket":     "core",
			"outcome":    "success",
			"cluster":    "test-cluster",
		})).To(Equal(1.0))
	})
})
