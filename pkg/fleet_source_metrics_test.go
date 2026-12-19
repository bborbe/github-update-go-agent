// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"context"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"

	pkg "github.com/bborbe/github-update-go-agent/pkg"
	"github.com/bborbe/github-update-go-agent/pkg/githubapimetrics"
)

// apiCounterValue returns the value of the series named name carrying every
// wanted label, failing the spec when the series is missing.
func apiCounterValue(
	reg *prometheus.Registry,
	name string,
	wanted map[string]string,
) float64 {
	families, err := reg.Gather()
	Expect(err).NotTo(HaveOccurred())
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := map[string]string{}
			for _, label := range metric.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}
			matches := true
			for key, value := range wanted {
				if labels[key] != value {
					matches = false
					break
				}
			}
			if matches {
				return metric.GetCounter().GetValue()
			}
		}
	}
	Fail("series " + name + " with labels " + labelsString(wanted) + " missing")
	return 0
}

func labelsString(labels map[string]string) string {
	out := ""
	for key, value := range labels {
		out += key + "=" + value + " "
	}
	return out
}

var _ = Describe("GitHub API metrics REST wiring", func() {
	It("counts a fleet lister request through the production constructor", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"repositories":[]}`))
		}))
		DeferCleanup(srv.Close)

		reg := prometheus.NewRegistry()
		githubapimetrics.Set(githubapimetrics.New(reg, "test-fleet", "4355227", "test-cluster"))
		DeferCleanup(func() { githubapimetrics.Set(nil) })

		lister := pkg.NewGitHubRepoListerForTest("token", srv.URL)
		repos, err := lister.ListRepos(context.Background(), "o")
		Expect(err).NotTo(HaveOccurred())
		Expect(repos).To(BeEmpty())

		Expect(apiCounterValue(reg, "github_api_calls_total", map[string]string{
			"service":    "test-fleet",
			"credential": "4355227",
			"bucket":     "core",
			"outcome":    "success",
			"cluster":    "test-cluster",
		})).To(Equal(1.0))
	})
})
