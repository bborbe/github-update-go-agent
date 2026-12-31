// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapimetrics

import "github.com/prometheus/client_golang/prometheus"

//counterfeiter:generate -o ../../mocks/github_api_metrics.go --fake-name GitHubAPIMetrics . Recorder

// Recorder records per-caller GitHub API counters. The service, credential
// and cluster labels are bound at construction.
type Recorder interface {
	// IncCall counts one call. outcome: "success", "error".
	IncCall(bucket string, outcome string)
	// IncRateLimited counts one rate-limited response. class: "unclassified".
	IncRateLimited(bucket string, class string)
	// AddCalls adds delta to the call counter for bucket/outcome. A run-once
	// process uses it to carry the value a previous run already pushed, so the
	// pushed series stays cumulative across runs.
	AddCalls(bucket string, outcome string, delta float64)
	// AddRateLimited adds delta to the rate-limited counter for bucket/class.
	AddRateLimited(bucket string, class string, delta float64)
}

// New registers the two shared github_api_* counters on registerer and
// pre-initialises every bounded label combination to 0. service is the
// deployed workload name (SERVICE_NAME); credential is the GitHub App id as a
// decimal string and must never be a token or any other secret; cluster is
// CLUSTER.
func New(
	registerer prometheus.Registerer,
	service string,
	credential string,
	cluster string,
) Recorder {
	m := &recorder{
		calls: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "github_api_calls_total",
				Help: "Total number of GitHub API calls by bucket and outcome; one increment per REST round trip or per gh invocation including failures, bucket derived from the request path or the gh subcommand arguments",
			},
			[]string{"service", "credential", "bucket", "outcome", "cluster"},
		),
		rateLimited: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "github_api_rate_limited_total",
				Help: "Total number of GitHub API rate-limited responses by bucket and class; triggered by 429 or 403 with X-RateLimit-Remaining: 0 or a Retry-After header, class is primary, secondary or unclassified from the shared bborbe/http classifier",
			},
			[]string{"service", "credential", "bucket", "class", "cluster"},
		),
		service:    service,
		credential: credential,
		cluster:    cluster,
	}
	registerer.MustRegister(m.calls)
	registerer.MustRegister(m.rateLimited)

	for _, bucket := range buckets {
		for _, outcome := range outcomes {
			m.calls.WithLabelValues(
				service, credential, bucket, outcome, cluster,
			).Add(0)
		}
		for _, class := range classes {
			m.rateLimited.WithLabelValues(
				service, credential, bucket, class, cluster,
			).Add(0)
		}
	}
	return m
}

type recorder struct {
	calls       *prometheus.CounterVec
	rateLimited *prometheus.CounterVec
	service     string
	credential  string
	cluster     string
}

func (m *recorder) IncCall(bucket string, outcome string) {
	m.calls.WithLabelValues(
		m.service, m.credential, bucket, outcome, m.cluster,
	).Inc()
}

func (m *recorder) IncRateLimited(bucket string, class string) {
	m.rateLimited.WithLabelValues(
		m.service, m.credential, bucket, class, m.cluster,
	).Inc()
}

func (m *recorder) AddCalls(bucket string, outcome string, delta float64) {
	m.calls.WithLabelValues(
		m.service, m.credential, bucket, outcome, m.cluster,
	).Add(delta)
}

func (m *recorder) AddRateLimited(bucket string, class string, delta float64) {
	m.rateLimited.WithLabelValues(
		m.service, m.credential, bucket, class, m.cluster,
	).Add(delta)
}
