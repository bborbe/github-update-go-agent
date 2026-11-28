// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import agentlib "github.com/bborbe/agent"

// FleetScanEmittedLine reports whether a fleet-scan run reached its `scanned=`
// report line.
//
// The scan step logs `scanned=…` and only then returns Done; every early return
// is failed or needs_input. So Done is the observable for "the line was
// emitted", and scanned=0 is still a line — an empty population is a success.
// A run that never got that far is a silent no-op, and a Job that exits 0 on
// one is invisible to the missed-night alerting.
func FleetScanEmittedLine(result *agentlib.Result) bool {
	return result != nil && result.Status == agentlib.AgentStatusDone
}
