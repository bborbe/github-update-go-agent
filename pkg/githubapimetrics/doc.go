// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package githubapimetrics records the per-caller GitHub API counters
// github_api_calls_total{service,credential,bucket,outcome,cluster} and
// github_api_rate_limited_total{service,credential,bucket,class,cluster} for
// the agent's two GitHub call paths: the REST transport (Transport) and the
// gh CLI exec boundary (CommandContext).
//
// The REST path counts one increment per HTTP round trip, with the bucket
// derived from the request path only.
//
// The gh path counts invocations, not the HTTP round trips gh makes inside
// one invocation (pagination, retries): gh runs in a child process this
// package cannot see inside, so the bucket is derived from the subcommand
// arguments and one invocation counts once.
package githubapimetrics
