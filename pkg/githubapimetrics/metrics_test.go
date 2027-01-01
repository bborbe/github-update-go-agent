// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapimetrics_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/bborbe/github-update-go-agent/pkg/githubapimetrics"
)

// seriesValue returns the value of the series named name carrying every
// wanted label, and whether the series exists.
func seriesValue(
	reg *prometheus.Registry,
	name string,
	wanted map[string]string,
) (float64, bool) {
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
				return metric.GetCounter().GetValue(), true
			}
		}
	}
	return 0, false
}

// callsValue reads github_api_calls_total for one bucket and outcome.
func callsValue(
	reg *prometheus.Registry,
	service, credential, bucket, outcome string,
) float64 {
	value, ok := seriesValue(reg, "github_api_calls_total", map[string]string{
		"service":    service,
		"credential": credential,
		"bucket":     bucket,
		"outcome":    outcome,
		"cluster":    "test-cluster",
	})
	Expect(ok).To(BeTrue(), "calls series %s/%s missing", bucket, outcome)
	return value
}

// rateLimitedValue reads github_api_rate_limited_total for one bucket and class.
func rateLimitedValue(
	reg *prometheus.Registry,
	service, credential, bucket, class string,
) float64 {
	value, ok := seriesValue(reg, "github_api_rate_limited_total", map[string]string{
		"service":    service,
		"credential": credential,
		"bucket":     bucket,
		"class":      class,
		"cluster":    "test-cluster",
	})
	Expect(ok).To(BeTrue(), "rate_limited series %s/%s missing", bucket, class)
	return value
}

var _ = Describe("New", func() {
	It("pre-initialises 6 call series and 9 rate-limited series to zero", func() {
		reg := prometheus.NewRegistry()
		githubapimetrics.New(reg, "test-service", "4355227", "test-cluster")

		Expect(testutil.CollectAndCount(reg, "github_api_calls_total")).To(Equal(6))
		Expect(testutil.CollectAndCount(reg, "github_api_rate_limited_total")).To(Equal(9))
		for _, bucket := range []string{"core", "search", "graphql"} {
			Expect(callsValue(reg, "test-service", "4355227", bucket, "success")).To(Equal(0.0))
			Expect(callsValue(reg, "test-service", "4355227", bucket, "error")).To(Equal(0.0))
			for _, class := range []string{"primary", "secondary", "unclassified"} {
				Expect(
					rateLimitedValue(reg, "test-service", "4355227", bucket, class),
				).To(Equal(0.0))
			}
		}
	})

	DescribeTable("pre-initialises every lane under its own service label",
		func(service string) {
			reg := prometheus.NewRegistry()
			githubapimetrics.New(reg, service, "4355244", "test-cluster")

			Expect(testutil.CollectAndCount(reg, "github_api_calls_total")).To(Equal(6))
			Expect(testutil.CollectAndCount(reg, "github_api_rate_limited_total")).To(Equal(9))
			Expect(callsValue(reg, service, "4355244", "core", "success")).To(Equal(0.0))
			Expect(rateLimitedValue(reg, service, "4355244", "core", "unclassified")).To(Equal(0.0))
		},
		Entry("github-update-go-agent", "github-update-go-agent"),
		Entry("build-fix-agent", "build-fix-agent"),
		Entry("vuln-fix-agent", "vuln-fix-agent"),
		Entry("github-fleet-scan", "github-fleet-scan"),
	)

	It("increments the labelled series on IncCall and IncRateLimited", func() {
		reg := prometheus.NewRegistry()
		rec := githubapimetrics.New(reg, "test-inc", "4355227", "test-cluster")
		rec.IncCall("core", "success")
		rec.IncRateLimited("core", "unclassified")

		Expect(callsValue(reg, "test-inc", "4355227", "core", "success")).To(Equal(1.0))
		Expect(rateLimitedValue(reg, "test-inc", "4355227", "core", "unclassified")).To(Equal(1.0))
	})
})
