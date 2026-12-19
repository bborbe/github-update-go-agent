// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapimetrics_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/github-update-go-agent/pkg/githubapimetrics"
)

var _ = Describe("BucketFromPath", func() {
	DescribeTable("derives the bucket from the request path only",
		func(path string, expected string) {
			Expect(githubapimetrics.BucketFromPath(path)).To(Equal(expected))
		},
		Entry("/search/issues is search", "/search/issues", "search"),
		Entry("/api/v3/search/issues is search", "/api/v3/search/issues", "search"),
		Entry("/graphql is graphql", "/graphql", "graphql"),
		Entry("/api/graphql is graphql", "/api/graphql", "graphql"),
		Entry("/repos/o/r/pulls is core", "/repos/o/r/pulls", "core"),
		Entry("/rate_limit is core", "/rate_limit", "core"),
		Entry("/search without trailing slash is core", "/search", "core"),
		Entry("/repos/o/search/x is core", "/repos/o/search/x", "core"),
		Entry("/graphql/x is core", "/graphql/x", "core"),
		Entry("empty path is core", "", "core"),
	)
})

var _ = Describe("BucketFromArgs", func() {
	DescribeTable(
		"derives the bucket from the gh subcommand arguments",
		func(args []string, expected string) {
			Expect(githubapimetrics.BucketFromArgs(args)).To(Equal(expected))
		},
		Entry("gh search issues is search", []string{"search", "issues", "--json", "x"}, "search"),
		Entry("gh api search/issues is search", []string{"api", "search/issues"}, "search"),
		Entry("gh api /search/issues is search", []string{"api", "/search/issues"}, "search"),
		Entry("gh api graphql is graphql", []string{"api", "graphql", "-f", "query=x"}, "graphql"),
		Entry(
			"gh api /graphql is graphql",
			[]string{"api", "/graphql", "-f", "query=x"},
			"graphql",
		),
		Entry("gh pr list is core", []string{"pr", "list", "--repo", "o/r"}, "core"),
		Entry("gh pr create is core", []string{"pr", "create", "--draft"}, "core"),
		Entry(
			"gh pr view is core",
			[]string{"pr", "view", "url", "--json", "state,isDraft"},
			"core",
		),
		Entry("gh run list is core", []string{"run", "list", "--repo", "o/r"}, "core"),
		Entry("gh run view is core", []string{"run", "view", "1", "--log-failed"}, "core"),
		Entry(
			"gh api /installation/repositories is core",
			[]string{"api", "/installation/repositories", "--paginate"},
			"core",
		),
		Entry("gh auth setup-git is core", []string{"auth", "setup-git"}, "core"),
		Entry("gh api with no argument is core", []string{"api"}, "core"),
		Entry("nil args is core", nil, "core"),
		Entry("empty args is core", []string{}, "core"),
	)
})
