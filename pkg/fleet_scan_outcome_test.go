// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	agentlib "github.com/bborbe/agent"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	pkg "github.com/bborbe/github-update-go-agent/pkg"
)

var _ = Describe("FleetScanEmittedLine", func() {
	It("is true for a Done result — scanned=0 still logs the line", func() {
		Expect(pkg.FleetScanEmittedLine(&agentlib.Result{
			Status: agentlib.AgentStatusDone,
		})).To(BeTrue())
	})

	It("is false for every status an early return can produce", func() {
		for _, status := range []agentlib.AgentStatus{
			agentlib.AgentStatusFailed,
			agentlib.AgentStatusNeedsInput,
			agentlib.AgentStatusInProgress,
		} {
			Expect(pkg.FleetScanEmittedLine(&agentlib.Result{Status: status})).To(BeFalse())
		}
	})

	It("is false for a nil result", func() {
		Expect(pkg.FleetScanEmittedLine(nil)).To(BeFalse())
	})
})
