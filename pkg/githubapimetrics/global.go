// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapimetrics

import "sync"

var (
	holderMu sync.RWMutex
	holder   Recorder
)

// Set installs the process-wide recorder (nil clears it). The holder exists
// because the GitHub REST clients and the gh exec sites are constructed across
// packages that do not import each other; main.go sets it once per run after
// building the per-run registry.
func Set(r Recorder) {
	holderMu.Lock()
	defer holderMu.Unlock()
	holder = r
}

// Current returns the installed recorder, or nil when none is installed.
func Current() Recorder {
	holderMu.RLock()
	defer holderMu.RUnlock()
	return holder
}
