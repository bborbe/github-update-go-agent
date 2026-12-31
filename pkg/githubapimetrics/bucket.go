// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapimetrics

import "strings"

const (
	bucketCore    = "core"
	bucketSearch  = "search"
	bucketGraphQL = "graphql"

	outcomeSuccess = "success"
	outcomeError   = "error"

	classPrimary      = "primary"
	classSecondary    = "secondary"
	classUnclassified = "unclassified"
)

var (
	buckets  = []string{bucketCore, bucketSearch, bucketGraphQL}
	outcomes = []string{outcomeSuccess, outcomeError}
	classes  = []string{classPrimary, classSecondary, classUnclassified}
)

// BucketFromPath returns the GitHub rate-limit bucket a REST request spends,
// derived from the request path only.
//
// The bucket is never derived from X-RateLimit-Resource or any other response
// header: that header belongs to the response and arrives after the call, so
// deriving the bucket from it (or from state left by a previous response)
// misattributes interleaved search and core calls.
func BucketFromPath(path string) string {
	switch {
	case strings.HasPrefix(path, "/search/"),
		strings.HasPrefix(path, "/api/v3/search/"):
		return bucketSearch
	case path == "/graphql", path == "/api/graphql":
		return bucketGraphQL
	default:
		return bucketCore
	}
}

// BucketFromArgs returns the GitHub rate-limit bucket a gh invocation spends,
// derived from the gh arguments after the binary (e.g. ["pr","list",...]).
//
// The bucket is never derived from a response header: gh's exit status and
// output are all this process sees, so the subcommand arguments are the only
// request-side signal.
func BucketFromArgs(args []string) string {
	if len(args) == 0 {
		return bucketCore
	}
	switch args[0] {
	case "search":
		return bucketSearch
	case "api":
		if len(args) > 1 {
			if strings.HasPrefix(args[1], "/search") || strings.HasPrefix(args[1], "search") {
				return bucketSearch
			}
			if strings.HasPrefix(args[1], "graphql") || strings.HasPrefix(args[1], "/graphql") {
				return bucketGraphQL
			}
		}
		return bucketCore
	default:
		return bucketCore
	}
}
