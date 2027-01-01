// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapimetrics_test

import (
	stderrors "errors"
	"io"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/bborbe/github-update-go-agent/pkg/githubapimetrics"
)

// errorRoundTripper always fails, to exercise the transport-error path.
type errorRoundTripper struct{}

func (errorRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, stderrors.New("dial tcp: connection refused")
}

// newTestClient installs rec as the process-wide recorder and returns a
// client whose transport is the production counting wrapper.
func newTestClient(rec githubapimetrics.Recorder) *http.Client {
	githubapimetrics.Set(rec)
	DeferCleanup(func() { githubapimetrics.Set(nil) })
	return &http.Client{Transport: githubapimetrics.Transport(http.DefaultTransport)}
}

var _ = Describe("Transport", func() {
	It("attributes interleaved search and core calls by request path, not response header", func() {
		step := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			step++
			switch {
			case r.URL.Path == "/search/issues" && step == 3:
				w.Header().Set("X-RateLimit-Resource", "search")
			case r.URL.Path == "/repos/o/r/pulls":
				w.Header().Set("X-RateLimit-Resource", "core")
			}
			_, _ = w.Write([]byte(`{}`))
		}))
		DeferCleanup(srv.Close)

		reg := prometheus.NewRegistry()
		client := newTestClient(
			githubapimetrics.New(reg, "test-interleave", "test-cred", "test-cluster"),
		)

		for _, path := range []string{"/search/issues", "/repos/o/r/pulls", "/search/issues"} {
			resp, err := client.Get(srv.URL + path)
			Expect(err).NotTo(HaveOccurred())
			Expect(resp.Body.Close()).To(Succeed())
		}

		Expect(callsValue(reg, "test-interleave", "test-cred", "search", "success")).To(Equal(2.0))
		Expect(callsValue(reg, "test-interleave", "test-cred", "core", "success")).To(Equal(1.0))
		Expect(callsValue(reg, "test-interleave", "test-cred", "graphql", "success")).To(Equal(0.0))
		for _, bucket := range []string{"core", "search", "graphql"} {
			Expect(callsValue(reg, "test-interleave", "test-cred", bucket, "error")).To(Equal(0.0))
		}
	})

	DescribeTable(
		"records status and rate-limit signals",
		func(status int, header map[string]string, path, bucket, credential string,
			wantCallsSuccess, wantCallsError float64, wantClass string) {
			srv := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					for key, value := range header {
						w.Header().Set(key, value)
					}
					w.WriteHeader(status)
					_, _ = w.Write([]byte(`{}`))
				}),
			)
			DeferCleanup(srv.Close)

			reg := prometheus.NewRegistry()
			client := newTestClient(
				githubapimetrics.New(reg, "test-status", credential, "test-cluster"),
			)

			resp, err := client.Get(srv.URL + path)
			Expect(err).NotTo(HaveOccurred())
			Expect(resp.Body.Close()).To(Succeed())

			Expect(
				callsValue(reg, "test-status", credential, bucket, "success"),
			).To(Equal(wantCallsSuccess))
			Expect(
				callsValue(reg, "test-status", credential, bucket, "error"),
			).To(Equal(wantCallsError))
			for _, class := range []string{"primary", "secondary", "unclassified"} {
				want := float64(0)
				if class == wantClass {
					want = 1
				}
				Expect(
					rateLimitedValue(reg, "test-status", credential, bucket, class),
				).To(Equal(want))
			}
		},
		Entry(
			"429 on core path",
			http.StatusTooManyRequests,
			nil,
			"/repos/o/r/pulls",
			"core",
			"test-429",
			0.0,
			1.0,
			"unclassified",
		),
		Entry(
			"403 with exhausted quota on core path",
			http.StatusForbidden,
			map[string]string{
				"X-RateLimit-Remaining": "0",
			},
			"/repos/o/r/pulls",
			"core",
			"test-403-rem",
			0.0,
			1.0,
			"primary",
		),
		Entry(
			"403 with retry-after on search path",
			http.StatusForbidden,
			map[string]string{
				"Retry-After": "60",
			},
			"/search/issues",
			"search",
			"test-403-ra",
			0.0,
			1.0,
			"secondary",
		),
		Entry(
			"403 with remaining quota is not rate limited",
			http.StatusForbidden,
			map[string]string{
				"X-RateLimit-Remaining": "4999",
			},
			"/repos/o/r/pulls",
			"core",
			"test-403-ok",
			0.0,
			1.0,
			"",
		),
		Entry(
			"404 is an error, not rate limited",
			http.StatusNotFound,
			nil,
			"/repos/o/r/pulls",
			"core",
			"test-404",
			0.0,
			1.0,
			"",
		),
		Entry(
			"200 is success",
			http.StatusOK,
			nil,
			"/repos/o/r/pulls",
			"core",
			"test-200",
			1.0,
			0.0,
			"",
		),
	)

	It("counts a transport error as an error in the search bucket", func() {
		reg := prometheus.NewRegistry()
		githubapimetrics.Set(githubapimetrics.New(reg, "test-err", "test-cred", "test-cluster"))
		DeferCleanup(func() { githubapimetrics.Set(nil) })
		client := &http.Client{Transport: githubapimetrics.Transport(errorRoundTripper{})}

		_, err := client.Get("https://api.github.com/search/issues")
		Expect(err).To(HaveOccurred())

		Expect(callsValue(reg, "test-err", "test-cred", "search", "error")).To(Equal(1.0))
		Expect(callsValue(reg, "test-err", "test-cred", "search", "success")).To(Equal(0.0))
		Expect(
			rateLimitedValue(reg, "test-err", "test-cred", "search", "unclassified"),
		).To(Equal(0.0))
	})

	It("leaves the response body readable for the caller after classifying", func() {
		const body = `{"message":"API rate limit exceeded"}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(body))
		}))
		DeferCleanup(srv.Close)

		reg := prometheus.NewRegistry()
		client := newTestClient(
			githubapimetrics.New(reg, "test-body-readable", "test-cred", "test-cluster"),
		)

		resp, err := client.Get(srv.URL + "/repos/o/r/pulls")
		Expect(err).NotTo(HaveOccurred())
		read, readErr := io.ReadAll(resp.Body)
		Expect(readErr).NotTo(HaveOccurred())
		Expect(string(read)).To(Equal(body))
		Expect(resp.Body.Close()).To(Succeed())

		Expect(
			rateLimitedValue(reg, "test-body-readable", "test-cred", "core", "primary"),
		).To(Equal(1.0))
	})

	It("passes through uncounted when no recorder is installed", func() {
		githubapimetrics.Set(nil)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{}`))
		}))
		DeferCleanup(srv.Close)

		client := &http.Client{Transport: githubapimetrics.Transport(http.DefaultTransport)}
		resp, err := client.Get(srv.URL + "/repos/o/r/pulls")
		Expect(err).NotTo(HaveOccurred())
		Expect(resp.Body.Close()).To(Succeed())
	})
})
