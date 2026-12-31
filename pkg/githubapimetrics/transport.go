// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapimetrics

import (
	"bytes"
	"io"
	"net/http"

	libhttp "github.com/bborbe/http"
)

// Transport wraps inner so every round trip is counted into the installed
// recorder (see Current). A nil recorder passes requests through unchanged.
// The bucket is derived from the request path only (see BucketFromPath).
func Transport(inner http.RoundTripper) http.RoundTripper {
	return &metricsTransport{inner: inner}
}

type metricsTransport struct {
	inner http.RoundTripper
}

func (t *metricsTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.inner.RoundTrip(req)
	record(req, resp, err)
	return resp, err
}

func record(req *http.Request, resp *http.Response, err error) {
	rec := Current()
	if rec == nil {
		return
	}
	bucket := bucketOfRequest(req)
	if err != nil || resp == nil {
		rec.IncCall(bucket, outcomeError)
		return
	}
	outcome := outcomeSuccess
	if resp.StatusCode >= http.StatusBadRequest {
		outcome = outcomeError
	}
	rec.IncCall(bucket, outcome)
	if isRateLimitedResponse(resp) {
		rec.IncRateLimited(bucket, rateLimitClass(resp))
	}
}

// rateLimitClass classifies resp with the shared GitHub rate-limit rule
// (bborbe/http ClassifyRateLimitResponse). The response body is read into a
// copy and restored so the caller still reads the full body.
func rateLimitClass(resp *http.Response) string {
	switch libhttp.ClassifyRateLimitResponse(resp, readAndRestoreBody(resp)) {
	case libhttp.RateLimitClassPrimary:
		return classPrimary
	case libhttp.RateLimitClassSecondary:
		return classSecondary
	default:
		return classUnclassified
	}
}

// readAndRestoreBody reads resp.Body to EOF and replaces it with a fresh
// reader over the same bytes, so the caller still reads the full body.
func readAndRestoreBody(resp *http.Response) []byte {
	if resp == nil || resp.Body == nil {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil {
		return nil
	}
	return body
}

func bucketOfRequest(req *http.Request) string {
	if req == nil || req.URL == nil {
		return bucketCore
	}
	return BucketFromPath(req.URL.Path)
}

// isRateLimitedResponse reports whether the response is a GitHub rate limit
// rejection: 429, or 403 carrying the quota-exhausted or retry-after signal.
// It reads headers only.
func isRateLimitedResponse(resp *http.Response) bool {
	if resp.StatusCode == http.StatusTooManyRequests {
		return true
	}
	if resp.StatusCode != http.StatusForbidden {
		return false
	}
	return resp.Header.Get("X-RateLimit-Remaining") == "0" ||
		resp.Header.Get("Retry-After") != ""
}
