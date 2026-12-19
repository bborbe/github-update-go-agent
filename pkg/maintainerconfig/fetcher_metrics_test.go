// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package maintainerconfig_test

import (
	"context"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/bborbe/github-update-go-agent/pkg/githubapimetrics"
	"github.com/bborbe/github-update-go-agent/pkg/maintainerconfig"
)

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
	Fail("series " + name + " missing")
	return 0
}

var _ = Describe("GitHub API metrics maintainer-config wiring", func() {
	It("counts a maintainer-config fetch through the production constructor", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(
				[]byte(`{"encoding":"base64","content":"Z29VcGRhdGU6CmF1dG9VcGRhdGU6IHRydWUK"}`),
			)
		}))
		DeferCleanup(srv.Close)

		reg := prometheus.NewRegistry()
		githubapimetrics.Set(
			githubapimetrics.New(reg, "test-maintainer", "4355227", "test-cluster"),
		)
		DeferCleanup(func() { githubapimetrics.Set(nil) })

		fetcher := maintainerconfig.NewHTTPFetcherForTest("token", srv.URL)
		_, err := fetcher.Fetch(context.Background(), "o", "r", "master")
		Expect(err).NotTo(HaveOccurred())

		Expect(apiCounterValue(reg, "github_api_calls_total", map[string]string{
			"service":    "test-maintainer",
			"credential": "4355227",
			"bucket":     "core",
			"outcome":    "success",
			"cluster":    "test-cluster",
		})).To(Equal(1.0))
	})
})
