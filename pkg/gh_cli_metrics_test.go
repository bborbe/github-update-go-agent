// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"context"
	"os"
	"path/filepath"

	libtime "github.com/bborbe/time"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"

	pkg "github.com/bborbe/github-update-go-agent/pkg"
	"github.com/bborbe/github-update-go-agent/pkg/githubapimetrics"
)

// installFakeGh writes an executable fake gh script into a temp dir and puts
// that dir first on PATH, so the production ghSubprocessEnv picks it up.
func installFakeGh(script string) string {
	dir := GinkgoT().TempDir()
	ghPath := filepath.Join(dir, "gh")
	Expect(os.WriteFile(ghPath, []byte("#!/bin/sh\n"+script+"\n"), 0o755)).To(Succeed())
	oldPath := os.Getenv("PATH")
	Expect(os.Setenv("PATH", dir+":"+oldPath)).To(Succeed())
	DeferCleanup(os.Setenv, "PATH", oldPath)
	return dir
}

var _ = Describe("GitHub API metrics gh exec boundary", func() {
	It("counts gh pr list and gh pr create invocations as core successes", func() {
		dir := installFakeGh(`case "$1 $2" in
  "pr list") echo '[]' ;;
  "pr create") echo 'https://github.com/o/r/pull/1' ;;
  *) echo '[]' ;;
esac`)

		reg := prometheus.NewRegistry()
		githubapimetrics.Set(githubapimetrics.New(reg, "test-gh", "4355227", "test-cluster"))
		DeferCleanup(func() { githubapimetrics.Set(nil) })

		cli := pkg.NewOSExecGhCli("token", libtime.NewCurrentDateTime())
		url, err := cli.FindOpenPRByHead(context.Background(), "o/r", "fix/update-go-abc1234")
		Expect(err).NotTo(HaveOccurred())
		Expect(url).To(Equal(""))

		url, err = cli.CreatePR(
			context.Background(), dir, "master", "fix/update-go-abc1234",
			"title", "body", pkg.PRTargetDraft, "",
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(url).To(Equal("https://github.com/o/r/pull/1"))

		Expect(apiCounterValue(reg, "github_api_calls_total", map[string]string{
			"service":    "test-gh",
			"credential": "4355227",
			"bucket":     "core",
			"outcome":    "success",
			"cluster":    "test-cluster",
		})).To(Equal(2.0))
	})

	It("counts a failing gh invocation as an error", func() {
		installFakeGh(`echo 'not found' >&2; exit 1`)

		reg := prometheus.NewRegistry()
		githubapimetrics.Set(githubapimetrics.New(reg, "test-gh-fail", "4355227", "test-cluster"))
		DeferCleanup(func() { githubapimetrics.Set(nil) })

		cli := pkg.NewOSExecGhCli("token", libtime.NewCurrentDateTime())
		_, err := cli.FindOpenPRByHead(context.Background(), "o/r", "fix/update-go-abc1234")
		Expect(err).To(HaveOccurred())

		Expect(apiCounterValue(reg, "github_api_calls_total", map[string]string{
			"service":    "test-gh-fail",
			"credential": "4355227",
			"bucket":     "core",
			"outcome":    "error",
			"cluster":    "test-cluster",
		})).To(Equal(1.0))
	})
})
