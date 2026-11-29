// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync/atomic"
	"time"

	agentlib "github.com/bborbe/agent"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	pkg "github.com/bborbe/github-update-go-agent/pkg"
)

var _ = Describe("FleetScanSource", func() {
	var ctx context.Context

	BeforeEach(func() {
		ctx = context.Background()
	})

	Describe("RepoLister", func() {
		It("follows pages and returns the sorted full_name values", func() {
			page1 := make([]map[string]string, 100)
			for i := range page1 {
				page1[i] = map[string]string{"full_name": fmt.Sprintf("bborbe/r%03d", i)}
			}
			page2 := []map[string]string{
				{"full_name": "bborbe/zzz"},
				{"full_name": "bborbe/aaa"},
			}
			var requestedPages []string
			server := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					Expect(r.URL.Path).To(Equal("/installation/repositories"))
					page := r.URL.Query().Get("page")
					requestedPages = append(requestedPages, page)
					repos := page2
					if page == "1" {
						repos = page1
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"repositories": repos})
				}),
			)
			defer server.Close()

			lister := pkg.NewGitHubRepoListerForTest("token", server.URL)
			repos, err := lister.ListRepos(ctx, "bborbe")
			Expect(err).To(BeNil())
			Expect(requestedPages).To(Equal([]string{"1", "2"}))

			expected := make([]string, 0, 102)
			for _, repo := range page1 {
				expected = append(expected, repo["full_name"])
			}
			for _, repo := range page2 {
				expected = append(expected, repo["full_name"])
			}
			sort.Strings(expected)
			Expect(repos).To(Equal(expected))
		})

		It("returns ErrFleetRateLimited on HTTP 403", func() {
			server := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusForbidden)
				}),
			)
			defer server.Close()

			lister := pkg.NewGitHubRepoListerForTest("token", server.URL)
			_, err := lister.ListRepos(ctx, "bborbe")
			Expect(err).NotTo(BeNil())
			Expect(stderrors.Is(err, pkg.ErrFleetRateLimited)).To(BeTrue())
		})
	})

	Describe("RepoFileFetcher", func() {
		It("returns the decoded bytes of a base64 file", func() {
			content := []byte("module github.com/bborbe/ip\n")
			wrapped := base64.StdEncoding.EncodeToString(content)
			server := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					Expect(r.URL.Path).To(Equal("/repos/bborbe/ip/contents/go.mod"))
					Expect(r.URL.Query().Get("ref")).To(BeEmpty())
					_ = json.NewEncoder(w).Encode(map[string]string{
						"encoding": "base64",
						// GitHub wraps base64 across lines.
						"content": wrapped[:8] + "\n" + wrapped[8:],
					})
				}),
			)
			defer server.Close()

			fetcher := pkg.NewGitHubRepoFileFetcherForTest("token", server.URL)
			data, err := fetcher.FetchFile(ctx, "bborbe/ip", "go.mod")
			Expect(err).To(BeNil())
			Expect(data).To(Equal(content))
		})

		It("returns ErrFleetFileNotFound on HTTP 404", func() {
			server := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusNotFound)
				}),
			)
			defer server.Close()

			fetcher := pkg.NewGitHubRepoFileFetcherForTest("token", server.URL)
			_, err := fetcher.FetchFile(ctx, "bborbe/ip", "go.mod")
			Expect(stderrors.Is(err, pkg.ErrFleetFileNotFound)).To(BeTrue())
		})

		It("redacts the body on HTTP 500", func() {
			const secret = "internal-path-that-must-not-leak"
			server := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte(secret))
				}),
			)
			defer server.Close()

			fetcher := pkg.NewGitHubRepoFileFetcherForTest("token", server.URL)
			_, err := fetcher.FetchFile(ctx, "bborbe/ip", "go.mod")
			Expect(err).NotTo(BeNil())
			Expect(err.Error()).To(ContainSubstring("status 500"))
			Expect(err.Error()).NotTo(ContainSubstring(secret))
		})

		It("returns ErrFleetRateLimited on HTTP 429", func() {
			server := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusTooManyRequests)
				}),
			)
			defer server.Close()

			fetcher := pkg.NewGitHubRepoFileFetcherForTest("token", server.URL)
			_, err := fetcher.FetchFile(ctx, "bborbe/ip", "go.mod")
			Expect(stderrors.Is(err, pkg.ErrFleetRateLimited)).To(BeTrue())
		})
	})
})

var _ = Describe("GITHUB_API_BASE_URL", func() {
	var ctx context.Context

	BeforeEach(func() {
		ctx = context.Background()
	})

	// newFleetStub returns a server that records the request path and answers
	// with a body valid for the fleet read seams. A bare HandlerFunc is used
	// deliberately: http.ServeMux 301-redirects "//repos" to "/repos", which
	// would mask a missing trailing-slash trim.
	newFleetStub := func() (*httptest.Server, *string) {
		var path string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.Path
			if r.URL.Path == "/installation/repositories" {
				_ = json.NewEncoder(w).Encode(map[string]any{"repositories": []any{}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{
				"encoding": "base64",
				"content":  base64.StdEncoding.EncodeToString([]byte("x")),
			})
		}))
		return server, &path
	}

	It("points the production lister at the stub", func() {
		server, path := newFleetStub()
		defer server.Close()
		GinkgoT().Setenv("GITHUB_API_BASE_URL", server.URL)

		_, err := pkg.NewGitHubRepoLister("").ListRepos(ctx, "bborbe")
		Expect(err).NotTo(HaveOccurred())
		Expect(*path).To(Equal("/installation/repositories"))
	})

	It("points the production file fetcher at the stub", func() {
		server, path := newFleetStub()
		defer server.Close()
		GinkgoT().Setenv("GITHUB_API_BASE_URL", server.URL)

		_, err := pkg.NewGitHubRepoFileFetcher("").FetchFile(ctx, "bborbe/ip", "go.mod")
		Expect(err).NotTo(HaveOccurred())
		Expect(*path).To(Equal("/repos/bborbe/ip/contents/go.mod"))
	})

	It("points the production token check at <stub>/rate_limit", func() {
		var path string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.Path
			_, _ = w.Write([]byte(`{"resources":{"core":{"limit":5000,"remaining":5000}}}`))
		}))
		defer server.Close()
		GinkgoT().Setenv("GITHUB_API_BASE_URL", server.URL)

		result, err := pkg.NewGHTokenCheckStep("tok").Run(ctx, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
		Expect(path).To(Equal("/rate_limit"))
	})

	It("trims a trailing slash from the base for the lister", func() {
		server, path := newFleetStub()
		defer server.Close()
		GinkgoT().Setenv("GITHUB_API_BASE_URL", server.URL+"/")

		_, err := pkg.NewGitHubRepoLister("").ListRepos(ctx, "bborbe")
		Expect(err).NotTo(HaveOccurred())
		Expect(*path).To(Equal("/installation/repositories"))
	})

	It("trims a trailing slash from the base for the file fetcher", func() {
		server, path := newFleetStub()
		defer server.Close()
		GinkgoT().Setenv("GITHUB_API_BASE_URL", server.URL+"/")

		_, err := pkg.NewGitHubRepoFileFetcher("").FetchFile(ctx, "bborbe/ip", "go.mod")
		Expect(err).NotTo(HaveOccurred())
		Expect(*path).To(Equal("/repos/bborbe/ip/contents/go.mod"))
	})

	It("trims a trailing slash from the base for the token check", func() {
		var path string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.Path
			_, _ = w.Write([]byte(`{"resources":{"core":{"limit":5000,"remaining":5000}}}`))
		}))
		defer server.Close()
		GinkgoT().Setenv("GITHUB_API_BASE_URL", server.URL+"/")

		result, err := pkg.NewGHTokenCheckStep("tok").Run(ctx, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
		Expect(path).To(Equal("/rate_limit"))
	})

	It("defaults to real GitHub when unset", func() {
		GinkgoT().Setenv("GITHUB_API_BASE_URL", "")
		Expect(pkg.GithubAPIBaseFromEnv()).To(Equal("https://api.github.com"))
		Expect(pkg.RateLimitURLFromEnv()).To(Equal("https://api.github.com/rate_limit"))
	})

	It("leaves the explicit-base seams on their handed base", func() {
		GinkgoT().Setenv("GITHUB_API_BASE_URL", "http://bogus.invalid")
		server, path := newFleetStub()
		defer server.Close()

		_, err := pkg.NewGitHubRepoListerForTest("", server.URL).ListRepos(ctx, "bborbe")
		Expect(err).NotTo(HaveOccurred())
		Expect(*path).To(Equal("/installation/repositories"))

		_, err = pkg.NewGitHubRepoFileFetcherForTest("", server.URL).
			FetchFile(ctx, "bborbe/ip", "go.mod")
		Expect(err).NotTo(HaveOccurred())
		Expect(*path).To(Equal("/repos/bborbe/ip/contents/go.mod"))
	})

	It("leaves the explicit-URL token seam on its handed URL", func() {
		GinkgoT().Setenv("GITHUB_API_BASE_URL", "http://bogus.invalid")
		var path string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.Path
			_, _ = w.Write([]byte(`{"resources":{"core":{"limit":5000,"remaining":5000}}}`))
		}))
		defer server.Close()

		result, err := pkg.NewGHTokenCheckStepForTest("tok", server.URL+"/rate_limit").
			Run(ctx, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Status).To(Equal(agentlib.AgentStatusDone))
		Expect(path).To(Equal("/rate_limit"))
	})
})

var _ = Describe("FleetScanSource rate-limit retry", func() {
	var ctx context.Context

	BeforeEach(func() {
		ctx = context.Background()
	})

	It("retries a rate-limited request after Retry-After", func() {
		var requests int32
		server := httptest.NewServer(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if atomic.AddInt32(&requests, 1) == 1 {
					w.Header().Set("Retry-After", "1")
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"repositories": []any{}})
			}),
		)
		defer server.Close()

		lister := pkg.NewGitHubRepoListerForTest("token", server.URL)
		repos, err := lister.ListRepos(ctx, "bborbe")
		Expect(err).NotTo(HaveOccurred())
		Expect(repos).To(BeEmpty())
		Expect(atomic.LoadInt32(&requests)).To(Equal(int32(2)))
	})

	It("defers a wait longer than the one-second budget", func() {
		var requests int32
		server := httptest.NewServer(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				atomic.AddInt32(&requests, 1)
				w.Header().Set("Retry-After", "4")
				w.WriteHeader(http.StatusTooManyRequests)
			}),
		)
		defer server.Close()

		lister := pkg.NewGitHubRepoListerForTest("token", server.URL)
		start := time.Now()
		_, err := lister.ListRepos(ctx, "bborbe")
		elapsed := time.Since(start)

		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("status 429"))
		Expect(err.Error()).NotTo(ContainSubstring("context deadline exceeded"))
		Expect(atomic.LoadInt32(&requests)).To(Equal(int32(1)))
		Expect(elapsed).To(BeNumerically("<", 5*time.Second))
	})
})
