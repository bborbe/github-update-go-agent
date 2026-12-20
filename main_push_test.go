// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/bborbe/github-update-go-agent/pkg/githubapimetrics"
)

// TestNewPusherPushesGithubAPICounters guards the grouping-label collision: the
// github_api_* counters carry a `service` label, so a `Grouping("service", …)`
// makes the pushgateway client fail the whole push ("already contains grouping
// label service") and no counter ever leaves the pod. The lane is separated by
// the job name instead.
func TestNewPusherPushesGithubAPICounters(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	registry := prometheus.NewRegistry()
	githubapimetrics.Set(githubapimetrics.New(registry, "github-fleet-scan", "4355227", "nuke-dev"))

	p := newPusher(srv.URL, "github-fleet-scan", "github-fleet-scan", registry)
	if err := p.Push(); err != nil {
		t.Fatalf("push: %v", err)
	}
	if want := "/metrics/job/agent_job_github_fleet_scan"; !strings.Contains(gotPath, want) {
		t.Fatalf("push path = %q, want substring %q", gotPath, want)
	}
}
