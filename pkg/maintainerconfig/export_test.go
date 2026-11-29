// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package maintainerconfig

// NewHTTPFetcherForTest constructs a fetcher pointed at a custom API base
// URL. Exported only via export_test.go so tests can substitute httptest
// server URLs without exposing the seam in the production API.
var NewHTTPFetcherForTest = newHTTPFetcherWithBase

// APIBaseFromEnv exposes the GITHUB_API_BASE_URL helper so the external test
// package can assert the unset default without issuing a request.
var APIBaseFromEnv = apiBaseFromEnv
