// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	pkg "github.com/bborbe/github-update-go-agent/pkg"
)

var _ = Describe("parseScannerOutput", func() {
	It("parses the osv-scanner shape", func() {
		rows := pkg.ParseScannerOutput("check",
			"GO-2026-1234 | stdlib | 1.26.5 | fixed 1.26.6\n")
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].ID).To(Equal("GO-2026-1234"))
		Expect(rows[0].Package).To(Equal("stdlib"))
		Expect(rows[0].FixedVersion).To(Equal("1.26.6"))
		Expect(rows[0].Scanner).To(Equal("osv-scanner"))
	})

	It("parses the govulncheck shape", func() {
		rows := pkg.ParseScannerOutput(
			"vulncheck",
			"GO-2026-5932\tgolang.org/x/crypto/openpgp@v0.0.0-20241113183425-a8a1ce24caf7 -> v0.38.0\tOpenPGP default weak\n",
		)
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].ID).To(Equal("GO-2026-5932"))
		Expect(rows[0].Package).To(Equal("golang.org/x/crypto/openpgp"))
		Expect(rows[0].FixedVersion).To(Equal("v0.38.0"))
		Expect(rows[0].Scanner).To(Equal("govulncheck"))
	})

	It("parses the trivy shape", func() {
		rows := pkg.ParseScannerOutput("trivy",
			"golang.org/x/net │ GO-2026-9998 │ HIGH │ 0.32.0 │ 0.36.0 │ summary\n")
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].ID).To(Equal("GO-2026-9998"))
		Expect(rows[0].Package).To(Equal("golang.org/x/net"))
		Expect(rows[0].FixedVersion).To(Equal("0.36.0"))
		Expect(rows[0].Scanner).To(Equal("trivy"))
	})

	It("parses the trivy shape with the Status column (real trivy ≥ 0.5x output)", func() {
		// trivy's table gained a Status cell between Severity and Installed
		// Version. The fixed version now sits one cell further right; a
		// parser still assuming the old layout reads the Installed version
		// as the fix (regression: golang.org/x/mod v0.37.0 reported as
		// fixed at v0.39.0, so the model's targeted go get was a no-op and
		// CI stayed red — GO-2026-6179/6180, CVE-2026-56864/56865).
		rows := pkg.ParseScannerOutput(
			"trivy",
			"golang.org/x/mod │ CVE-2026-56864 │ HIGH │ fixed │ v0.39.0 │ 0.40.0 │ A malicious GOSUMDB was capable of serving arbitrary module\n",
		)
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].ID).To(Equal("CVE-2026-56864"))
		Expect(rows[0].Package).To(Equal("golang.org/x/mod"))
		Expect(rows[0].FixedVersion).To(Equal("0.40.0"))
		Expect(rows[0].Scanner).To(Equal("trivy"))
	})

	It("returns an empty table for empty output", func() {
		Expect(pkg.ParseScannerOutput("check", "")).To(BeEmpty())
	})

	It("skips lines without an advisory ID", func() {
		rows := pkg.ParseScannerOutput("check",
			"make: Entering directory '/tmp/x'\nNo unignored vulnerabilities found\n")
		Expect(rows).To(BeEmpty())
	})

	It("falls back to a target-derived scanner for an unknown shape", func() {
		rows := pkg.ParseScannerOutput("precommit", "GO-2026-9999 somewhere\n")
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].ID).To(Equal("GO-2026-9999"))
		Expect(rows[0].Package).To(Equal(""))
		Expect(rows[0].FixedVersion).To(Equal(""))
		Expect(rows[0].Scanner).To(Equal("precommit"))
	})

	It("maps a vulncheck-target fallback to govulncheck", func() {
		rows := pkg.ParseScannerOutput("vulncheck", "GO-2026-9999\n")
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].Scanner).To(Equal("govulncheck"))
	})

	It("maps osv-scanner and trivy target fallbacks", func() {
		Expect(
			pkg.ParseScannerOutput("osv-scanner", "GO-2026-9999\n")[0].Scanner,
		).To(Equal("osv-scanner"))
		Expect(pkg.ParseScannerOutput("trivy", "GO-2026-9999\n")[0].Scanner).To(Equal("trivy"))
	})

	It("captures a full ID and never truncates to its prefix", func() {
		rows := pkg.ParseScannerOutput("check", "GO-2026-50260 | stdlib | 1.26.5 | fixed 1.26.6\n")
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].ID).To(Equal("GO-2026-50260"))
	})

	It("skips non-ID noise and accumulates rows across the full captured output", func() {
		raw := "make: Entering directory '/tmp/x'\n" +
			"GO-2026-1234 | stdlib | 1.26.5 | fixed 1.26.6\n" +
			"No unignored vulnerabilities found\n" +
			"GO-2026-5932\tgolang.org/x/crypto/openpgp@v0.0.0-20241113183425-a8a1ce24caf7 -> v0.38.0\tOpenPGP default weak\n" +
			"make: Leaving directory '/tmp/x'\n"
		rows := pkg.ParseScannerOutput("check", raw)
		Expect(rows).To(HaveLen(2))
		Expect(rows[0].ID).To(Equal("GO-2026-1234"))
		Expect(rows[1].ID).To(Equal("GO-2026-5932"))
	})
})

var _ = Describe("detectGateTargets", func() {
	var (
		ctx     context.Context
		workdir string
	)
	writeMakefile := func(name, content string) {
		Expect(os.WriteFile(filepath.Join(workdir, name), []byte(content), 0o644)).To(Succeed())
	}

	BeforeEach(func() {
		ctx = context.Background()
		var err error
		workdir, err = os.MkdirTemp("", "scanner-table-test-")
		Expect(err).To(BeNil())
	})
	AfterEach(func() {
		Expect(os.RemoveAll(workdir)).To(Succeed())
	})

	It("returns check+vulncheck in preference order when both are defined", func() {
		writeMakefile("Makefile", ".PHONY: check vulncheck\ncheck:\n\t@:\nvulncheck:\n\t@:\n")
		targets, err := pkg.DetectGateTargets(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(targets).To(Equal([]string{"check", "vulncheck"}))
	})

	It("returns precommit when only it is defined", func() {
		writeMakefile("Makefile", "precommit: lint test\n\t@echo done\n")
		targets, err := pkg.DetectGateTargets(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(targets).To(Equal([]string{"precommit"}))
	})

	It("does not count a known target inside a recipe line", func() {
		writeMakefile("Makefile", "build:\n\tcheck:\n\t@echo hi\n")
		targets, err := pkg.DetectGateTargets(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(targets).To(BeNil())
	})

	It("returns nil when none of the known targets are defined", func() {
		writeMakefile("Makefile", "build:\n\t@echo hi\n")
		targets, err := pkg.DetectGateTargets(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(targets).To(BeNil())
	})

	It("returns nil when the Makefile is missing", func() {
		targets, err := pkg.DetectGateTargets(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(targets).To(BeNil())
	})

	It("detects a target defined only in Makefile.precommit", func() {
		writeMakefile("Makefile.precommit", "vulncheck:\n\t@echo scan\n")
		targets, err := pkg.DetectGateTargets(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(targets).To(Equal([]string{"vulncheck"}))
	})

	It("wraps a non-IsNotExist Makefile read failure", func() {
		// A directory is unreadable as a file — a real error, not IsNotExist.
		Expect(os.Mkdir(filepath.Join(workdir, "Makefile"), 0o755)).To(Succeed())
		targets, err := pkg.DetectGateTargets(ctx, workdir)
		Expect(err).NotTo(BeNil())
		Expect(err.Error()).To(ContainSubstring("read Makefile"))
		Expect(targets).To(BeNil())
	})
})

var _ = Describe("scanGateTargets", func() {
	var (
		ctx     context.Context
		workdir string
	)
	writeMakefile := func(name, content string) {
		Expect(os.WriteFile(filepath.Join(workdir, name), []byte(content), 0o644)).To(Succeed())
	}

	BeforeEach(func() {
		ctx = context.Background()
		var err error
		workdir, err = os.MkdirTemp("", "scan-gate-targets-test-")
		Expect(err).To(BeNil())
	})
	AfterEach(func() {
		Expect(os.RemoveAll(workdir)).To(Succeed())
	})

	It("returns the scanner targets in preference order when the repo defines them", func() {
		writeMakefile(
			"Makefile.precommit",
			"precommit: ensure format generate test check addlicense\n\t@:\n"+
				"check: lint vet vulncheck osv-scanner trivy\n\t@:\n"+
				"vulncheck:\n\t@:\nosv-scanner:\n\t@:\ntrivy:\n\t@:\n",
		)
		targets, err := pkg.ScanGateTargets(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(targets).To(Equal([]string{"vulncheck", "osv-scanner", "trivy"}))
	})

	It("returns only the scanner targets the repo defines", func() {
		writeMakefile(
			"Makefile.precommit",
			"precommit: check\n\t@:\ncheck: lint vulncheck\n\t@:\nvulncheck:\n\t@:\n",
		)
		targets, err := pkg.ScanGateTargets(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(targets).To(Equal([]string{"vulncheck"}))
	})

	It("falls back to the gate targets when no scanner target is defined", func() {
		writeMakefile("Makefile", ".PHONY: check\ncheck:\n\t@:\n")
		targets, err := pkg.ScanGateTargets(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(targets).To(Equal([]string{"check"}))
	})

	It("returns nil when neither a scanner target nor a gate target is defined", func() {
		writeMakefile("Makefile", "build:\n\t@echo hi\n")
		targets, err := pkg.ScanGateTargets(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(targets).To(BeNil())
	})

	It("wraps a non-IsNotExist Makefile read failure", func() {
		Expect(os.Mkdir(filepath.Join(workdir, "Makefile"), 0o755)).To(Succeed())
		targets, err := pkg.ScanGateTargets(ctx, workdir)
		Expect(err).NotTo(BeNil())
		Expect(err.Error()).To(ContainSubstring("read Makefile"))
		Expect(targets).To(BeNil())
	})
})

var _ = Describe("validatePlanAgainstTable", func() {
	var ctx = context.Background()

	It("returns nil when every plan ID is in the table", func() {
		table := pkg.ScannerTable{{ID: "GO-2026-1234"}}
		plan := &pkg.PlanOutput{Vulns: []pkg.PlanVuln{{ID: "GO-2026-1234"}}}
		Expect(pkg.ValidatePlanAgainstTable(ctx, plan, table)).To(BeNil())
	})

	It("errors naming a plan ID absent from the table", func() {
		table := pkg.ScannerTable{{ID: "GO-2026-1234"}}
		plan := &pkg.PlanOutput{Vulns: []pkg.PlanVuln{{ID: "GO-2025-3283"}}}
		err := pkg.ValidatePlanAgainstTable(ctx, plan, table)
		Expect(err).NotTo(BeNil())
		Expect(err.Error()).To(ContainSubstring("GO-2025-3283"))
	})

	It("errors on a prefix-collision ID (exact match, not prefix)", func() {
		table := pkg.ScannerTable{{ID: "GO-2026-5026"}}
		plan := &pkg.PlanOutput{Vulns: []pkg.PlanVuln{{ID: "GO-2026-50260"}}}
		err := pkg.ValidatePlanAgainstTable(ctx, plan, table)
		Expect(err).NotTo(BeNil())
		Expect(err.Error()).To(ContainSubstring("GO-2026-50260"))
	})
})

var _ = Describe("filterSuppressedVulns", func() {
	It("returns the vulns unchanged when suppressed is empty", func() {
		vulns := []pkg.PlanVuln{{ID: "GO-2026-1234"}, {ID: "GO-2026-5932"}}
		Expect(pkg.FilterSuppressedVulns(vulns, nil)).To(Equal(vulns))
	})

	It("drops plan vulns whose ID is suppressed", func() {
		vulns := []pkg.PlanVuln{{ID: "GO-2026-1234"}, {ID: "GHSA-pxq6-2prw-chj9"}}
		filtered := pkg.FilterSuppressedVulns(vulns, map[string]bool{"GHSA-pxq6-2prw-chj9": true})
		Expect(filtered).To(HaveLen(1))
		Expect(filtered[0].ID).To(Equal("GO-2026-1234"))
	})

	It("keeps a non-suppressed longer ID when only its prefix is suppressed (exact match)", func() {
		vulns := []pkg.PlanVuln{{ID: "GO-2026-50260"}, {ID: "GO-2026-5026"}}
		filtered := pkg.FilterSuppressedVulns(vulns, map[string]bool{"GO-2026-5026": true})
		Expect(filtered).To(HaveLen(1))
		Expect(filtered[0].ID).To(Equal("GO-2026-50260"))
	})
})

var _ = Describe("ScannerTable", func() {
	It("Contains and Row match IDs exactly", func() {
		table := pkg.ScannerTable{{ID: "GO-2026-5026"}}
		Expect(table.Contains("GO-2026-5026")).To(BeTrue())
		Expect(table.Contains("GO-2026-50260")).To(BeFalse())

		row, ok := table.Row("GO-2026-5026")
		Expect(ok).To(BeTrue())
		Expect(row.ID).To(Equal("GO-2026-5026"))

		_, ok = table.Row("GO-2026-50260")
		Expect(ok).To(BeFalse())
	})

	It("RenderScannerTable renders one row per finding", func() {
		table := pkg.ScannerTable{
			{ID: "GO-2026-1234", Package: "stdlib", FixedVersion: "1.26.6", Scanner: "osv-scanner"},
			{ID: "CVE-2026-9999", Scanner: "govulncheck"},
		}
		Expect(pkg.RenderScannerTable(table)).To(Equal(
			"GO-2026-1234 | stdlib | 1.26.6 | osv-scanner\nCVE-2026-9999 |  |  | govulncheck",
		))
	})
})

var _ = Describe("loadSuppressedVulnIDs", func() {
	var (
		ctx     context.Context
		workdir string
	)
	writeFile := func(name, content string) {
		Expect(os.WriteFile(filepath.Join(workdir, name), []byte(content), 0o644)).To(Succeed())
	}

	BeforeEach(func() {
		ctx = context.Background()
		var err error
		workdir, err = os.MkdirTemp("", "suppressed-test-")
		Expect(err).To(BeNil())
	})
	AfterEach(func() {
		Expect(os.RemoveAll(workdir)).To(Succeed())
	})

	It("returns an empty set when no suppression surface exists", func() {
		suppressed, err := pkg.LoadSuppressedVulnIDs(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(suppressed).To(BeEmpty())
	})

	It("reads [[IgnoredVulns]] ids from .osv-scanner.toml", func() {
		writeFile(".osv-scanner.toml", `
[[IgnoredVulns]]
id = "GO-2026-5064"
reason = "docker indirect, no fix"

[[IgnoredVulns]]
id = "GHSA-pxq6-2prw-chj9"
reason = "no fix"
`)
		suppressed, err := pkg.LoadSuppressedVulnIDs(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(suppressed).To(HaveKey("GO-2026-5064"))
		Expect(suppressed).To(HaveKey("GHSA-pxq6-2prw-chj9"))
	})

	It("reads one ID per line from .trivyignore with comments", func() {
		writeFile(".trivyignore", `# fleet no-fix
GO-2026-5932 # x/crypto no fix
CVE-2026-56864
`)
		suppressed, err := pkg.LoadSuppressedVulnIDs(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(suppressed).To(HaveKey("GO-2026-5932"))
		Expect(suppressed).To(HaveKey("CVE-2026-56864"))
	})

	It("reads VULNCHECK_IGNORE from Makefile", func() {
		writeFile("Makefile", "VULNCHECK_IGNORE ?= GO-2026-4923 GO-2026-5338\n")
		suppressed, err := pkg.LoadSuppressedVulnIDs(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(suppressed).To(HaveKey("GO-2026-4923"))
		Expect(suppressed).To(HaveKey("GO-2026-5338"))
	})

	It("reads VULNCHECK_IGNORE from Makefile.precommit", func() {
		writeFile("Makefile.precommit", "VULNCHECK_IGNORE ?= GO-2026-5622\n")
		suppressed, err := pkg.LoadSuppressedVulnIDs(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(suppressed).To(HaveKey("GO-2026-5622"))
	})

	It("accumulates VULNCHECK_IGNORE across continuation lines", func() {
		writeFile("Makefile", "VULNCHECK_IGNORE ?= GO-2026-4923 GO-2026-5338 \\\n\tGO-2026-5622\n")
		suppressed, err := pkg.LoadSuppressedVulnIDs(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(suppressed).To(HaveKey("GO-2026-4923"))
		Expect(suppressed).To(HaveKey("GO-2026-5338"))
		Expect(suppressed).To(HaveKey("GO-2026-5622"))
	})

	It("does not misread a longer ID as its prefix in the same surface", func() {
		// GO-2026-50260 present in the same Makefile list as GO-2026-5026: the
		// regex must capture each verbatim, never truncate the longer ID to its
		// shorter prefix (spec: exact ID matching, never substring).
		writeFile("Makefile", "VULNCHECK_IGNORE ?= GO-2026-5026 GO-2026-50260\n")
		suppressed, err := pkg.LoadSuppressedVulnIDs(ctx, workdir)
		Expect(err).To(BeNil())
		Expect(suppressed).To(HaveKey("GO-2026-5026"))
		Expect(suppressed).To(HaveKey("GO-2026-50260"))
	})

	It("errors on an unreadable suppression surface", func() {
		Expect(os.Mkdir(filepath.Join(workdir, ".trivyignore"), 0o755)).To(Succeed())
		suppressed, err := pkg.LoadSuppressedVulnIDs(ctx, workdir)
		Expect(err).NotTo(BeNil())
		Expect(err.Error()).To(ContainSubstring(".trivyignore"))
		Expect(suppressed).To(BeNil())
	})
})

var _ = Describe("ScannerTable.FilterSuppressed", func() {
	It("returns the table unchanged when suppressed is empty", func() {
		table := pkg.ScannerTable{{ID: "GO-2026-1234"}, {ID: "GO-2026-5932"}}
		Expect(table.FilterSuppressed(nil)).To(Equal(table))
	})

	It("drops rows whose ID is suppressed", func() {
		table := pkg.ScannerTable{{ID: "GO-2026-1234"}, {ID: "GO-2026-5932"}}
		filtered := table.FilterSuppressed(map[string]bool{"GO-2026-5932": true})
		Expect(filtered).To(HaveLen(1))
		Expect(filtered[0].ID).To(Equal("GO-2026-1234"))
	})

	It("keeps a longer ID when only its prefix is suppressed (exact match)", func() {
		table := pkg.ScannerTable{{ID: "GO-2026-50260"}, {ID: "GO-2026-5026"}}
		filtered := table.FilterSuppressed(map[string]bool{"GO-2026-5026": true})
		Expect(filtered).To(HaveLen(1))
		Expect(filtered[0].ID).To(Equal("GO-2026-50260"))
	})
})

var _ = Describe("ScannerTable.collapseExternalDuplicates", func() {
	It("returns a table with no external row unchanged, order included", func() {
		table := pkg.ScannerTable{
			{ID: "GO-2026-1234", Scanner: "osv-scanner", FixedVersion: "1.26.6"},
			{ID: "GO-2026-5932", Scanner: "govulncheck", FixedVersion: "v0.38.0"},
			{ID: "GO-2026-5932", Scanner: "trivy", FixedVersion: "v0.39.0"},
		}
		Expect(pkg.CollapseExternalDuplicates(table)).To(Equal(table))
	})

	It("keeps the external row when the scanner row carries no fixed version", func() {
		table := pkg.ScannerTable{
			{ID: "CVE-2026-7001", Scanner: "external:osv-feed", FixedVersion: "v0.36.0"},
			{ID: "CVE-2026-7001", Scanner: "check"},
			{ID: "GO-2026-1234", Scanner: "osv-scanner", FixedVersion: "1.26.6"},
		}
		collapsed := pkg.CollapseExternalDuplicates(table)
		Expect(collapsed).To(HaveLen(2))
		Expect(collapsed[0].ID).To(Equal("CVE-2026-7001"))
		Expect(collapsed[0].Scanner).To(Equal("external:osv-feed"))
		Expect(collapsed[0].FixedVersion).To(Equal("v0.36.0"))
		Expect(collapsed[1].ID).To(Equal("GO-2026-1234"))
	})

	It("keeps the scanner row when it carries a real fixed version", func() {
		table := pkg.ScannerTable{
			{ID: "CVE-2026-7001", Scanner: "external:osv-feed", FixedVersion: "v0.36.0"},
			{ID: "CVE-2026-7001", Scanner: "osv-scanner", FixedVersion: "v0.40.0"},
		}
		collapsed := pkg.CollapseExternalDuplicates(table)
		Expect(collapsed).To(HaveLen(1))
		Expect(collapsed[0].FixedVersion).To(Equal("v0.40.0"))
		Expect(collapsed[0].Scanner).To(Equal("osv-scanner"))
		Expect(collapsed[0].Scanner).NotTo(HavePrefix("external:"))
	})

	It("keeps the first fixed-version-bearing scanner row when several collide", func() {
		table := pkg.ScannerTable{
			{ID: "CVE-2026-7001", Scanner: "external:osv-feed", FixedVersion: "v0.36.0"},
			{ID: "CVE-2026-7001", Scanner: "check"},
			{ID: "CVE-2026-7001", Scanner: "osv-scanner", FixedVersion: "v0.40.0"},
			{ID: "CVE-2026-7001", Scanner: "trivy", FixedVersion: "v0.41.0"},
		}
		collapsed := pkg.CollapseExternalDuplicates(table)
		Expect(collapsed).To(HaveLen(1))
		Expect(collapsed[0].Scanner).To(Equal("osv-scanner"))
		Expect(collapsed[0].FixedVersion).To(Equal("v0.40.0"))
	})

	It("drops every scanner row for the external ID when all carry no fixed version", func() {
		table := pkg.ScannerTable{
			{ID: "CVE-2026-7001", Scanner: "external:osv-feed", FixedVersion: "v0.36.0"},
			{ID: "CVE-2026-7001", Scanner: "check"},
			{ID: "CVE-2026-7001", Scanner: "vulncheck"},
		}
		collapsed := pkg.CollapseExternalDuplicates(table)
		Expect(collapsed).To(HaveLen(1))
		Expect(collapsed[0].Scanner).To(Equal("external:osv-feed"))
	})

	It("leaves rows of a different ID untouched", func() {
		table := pkg.ScannerTable{
			{ID: "CVE-2026-7001", Scanner: "external:osv-feed", FixedVersion: "v0.36.0"},
			{ID: "CVE-2026-7001", Scanner: "check"},
			{ID: "GO-2026-1234", Scanner: "osv-scanner", FixedVersion: "1.26.6"},
			{ID: "GO-2026-1234", Scanner: "trivy", FixedVersion: "1.26.6"},
		}
		collapsed := pkg.CollapseExternalDuplicates(table)
		Expect(collapsed).To(HaveLen(3))
		Expect(collapsed[0].ID).To(Equal("CVE-2026-7001"))
		Expect(collapsed[0].Scanner).To(Equal("external:osv-feed"))
		Expect(collapsed[1].Scanner).To(Equal("osv-scanner"))
		Expect(collapsed[2].Scanner).To(Equal("trivy"))
	})
})

var _ = Describe("parkMessage", func() {
	It("carries the verbatim scanner row and the three suppression surfaces", func() {
		table := pkg.ScannerTable{
			{ID: "GO-2026-5932", Scanner: "govulncheck", FixedVersion: "v0.38.0"},
		}
		msg := pkg.ParkMessage(
			[]pkg.PlanVuln{{ID: "GO-2026-5932", Action: "park", Reason: "no upstream fix"}},
			table,
		)
		Expect(
			msg,
		).To(ContainSubstring("GO-2026-5932 (scanner=govulncheck, fixed_version=v0.38.0)"))
		Expect(msg).To(ContainSubstring("VULNCHECK_IGNORE"))
		Expect(msg).To(ContainSubstring(".osv-scanner.toml"))
		Expect(msg).To(ContainSubstring(".trivyignore"))
		Expect(msg).NotTo(ContainSubstring("no upstream fix"))
	})

	It("falls back to the plan vuln's scanner when the row is missing from the table", func() {
		msg := pkg.ParkMessage(
			[]pkg.PlanVuln{{ID: "GO-9999-0001", Action: "park", Scanner: "trivy"}},
			pkg.ScannerTable{},
		)
		Expect(msg).To(ContainSubstring("GO-9999-0001 (scanner=trivy, fixed_version=)"))
		Expect(msg).To(ContainSubstring("VULNCHECK_IGNORE"))
	})

	It("names the bump as the alternative to a suppression", func() {
		msg := pkg.ParkMessage(
			[]pkg.PlanVuln{{ID: "GO-9999-0002", Action: "park", Scanner: "govulncheck"}},
			pkg.ScannerTable{},
		)
		Expect(msg).To(ContainSubstring("bump instead of suppressing"))
	})
})

var _ = Describe("reclassifyFixableParks", func() {
	It("moves a parked finding with a populated fixed_version onto the fix path", func() {
		plan := &pkg.PlanOutput{Vulns: []pkg.PlanVuln{
			{ID: "GO-2026-6859", Action: "park", FixedVersion: "v1.27.4"},
		}}
		moved := pkg.ReclassifyFixableParks(plan, pkg.ScannerTable{})
		Expect(moved).To(Equal([]string{"GO-2026-6859"}))
		Expect(plan.Vulns[0].Action).To(Equal("fix"))
		Expect(plan.Vulns[0].Reason).To(ContainSubstring("v1.27.4"))
	})

	It("reclassifies when only the scanner table carries the fix", func() {
		plan := &pkg.PlanOutput{Vulns: []pkg.PlanVuln{
			{ID: "GO-2026-6859", Action: "park"},
		}}
		table := pkg.ScannerTable{
			{ID: "GO-2026-6859", Scanner: "govulncheck", FixedVersion: "v1.27.4"},
		}
		moved := pkg.ReclassifyFixableParks(plan, table)
		Expect(moved).To(Equal([]string{"GO-2026-6859"}))
		Expect(plan.Vulns[0].Action).To(Equal("fix"))
		Expect(plan.Vulns[0].FixedVersion).To(Equal("v1.27.4"))
	})

	It("prefers the scanner table's version over the plan's", func() {
		plan := &pkg.PlanOutput{Vulns: []pkg.PlanVuln{
			{ID: "GO-2026-6859", Action: "park", FixedVersion: "v1.27.3"},
		}}
		table := pkg.ScannerTable{
			{ID: "GO-2026-6859", Scanner: "govulncheck", FixedVersion: "v1.27.4"},
		}
		pkg.ReclassifyFixableParks(plan, table)
		Expect(plan.Vulns[0].FixedVersion).To(Equal("v1.27.4"))
	})

	It("leaves a park with an empty fixed_version on the park path", func() {
		plan := &pkg.PlanOutput{Vulns: []pkg.PlanVuln{
			{ID: "GO-0000-0001", Action: "park", FixedVersion: ""},
		}}
		Expect(pkg.ReclassifyFixableParks(plan, pkg.ScannerTable{})).To(BeEmpty())
		Expect(plan.Vulns[0].Action).To(Equal("park"))
	})

	It("treats a whitespace-only fixed_version as empty", func() {
		plan := &pkg.PlanOutput{Vulns: []pkg.PlanVuln{
			{ID: "GO-0000-0002", Action: "park", FixedVersion: "   "},
		}}
		Expect(pkg.ReclassifyFixableParks(plan, pkg.ScannerTable{})).To(BeEmpty())
		Expect(plan.Vulns[0].Action).To(Equal("park"))
	})

	It("leaves an already-fix finding untouched", func() {
		plan := &pkg.PlanOutput{Vulns: []pkg.PlanVuln{
			{ID: "GO-2026-1234", Action: "fix", FixedVersion: "v0.39.0"},
		}}
		Expect(pkg.ReclassifyFixableParks(plan, pkg.ScannerTable{})).To(BeEmpty())
		Expect(plan.Vulns[0].Action).To(Equal("fix"))
	})

	It("corrects a stdlib finding's package and records the go_bump", func() {
		plan := &pkg.PlanOutput{Vulns: []pkg.PlanVuln{
			{
				ID:           "GO-2026-6859",
				Package:      "github.com/bborbe/agent-claude",
				Action:       "park",
				FixedVersion: "v1.27.4",
			},
		}}
		// The scanner reports a stdlib fix as `go1.27.4`, not `v1.27.4`.
		table := pkg.ScannerTable{
			{
				ID:           "GO-2026-6859",
				Package:      "stdlib",
				Scanner:      "govulncheck",
				FixedVersion: "go1.27.4",
			},
		}
		pkg.ReclassifyFixableParks(plan, table)
		Expect(plan.Vulns[0].Action).To(Equal("fix"))
		Expect(plan.Vulns[0].Package).To(Equal("stdlib"))
		Expect(plan.Vulns[0].FixedVersion).To(Equal("v1.27.4"))
		Expect(plan.GoBump).NotTo(BeNil())
		Expect(plan.GoBump.To).To(Equal("v1.27.4"))
	})

	It("leaves a module finding without a go_bump", func() {
		plan := &pkg.PlanOutput{Vulns: []pkg.PlanVuln{
			{
				ID:           "GO-2026-5932",
				Package:      "golang.org/x/crypto/openpgp",
				Action:       "park",
				FixedVersion: "v0.38.0",
			},
		}}
		table := pkg.ScannerTable{
			{
				ID:           "GO-2026-5932",
				Package:      "golang.org/x/crypto/openpgp",
				Scanner:      "govulncheck",
				FixedVersion: "v0.38.0",
			},
		}
		pkg.ReclassifyFixableParks(plan, table)
		Expect(plan.Vulns[0].Action).To(Equal("fix"))
		Expect(plan.GoBump).To(BeNil())
	})

	It("raises an existing go_bump that does not reach the fix", func() {
		plan := &pkg.PlanOutput{
			GoBump: &pkg.GoBump{From: "1.27.3", To: "v1.27.3"},
			Vulns: []pkg.PlanVuln{
				{ID: "GO-2026-6859", Package: "stdlib", Action: "park", FixedVersion: "v1.27.4"},
			},
		}
		pkg.ReclassifyFixableParks(plan, pkg.ScannerTable{})
		Expect(plan.GoBump.To).To(Equal("v1.27.4"))
	})
})

var _ = Describe("ScannerTable.Row", func() {
	It("prefers a duplicate row that carries a fixed version", func() {
		table := pkg.ScannerTable{
			{ID: "GO-2026-0001", Scanner: "trivy"},
			{ID: "GO-2026-0001", Scanner: "govulncheck", FixedVersion: "v1.2.3"},
		}
		row, ok := table.Row("GO-2026-0001")
		Expect(ok).To(BeTrue())
		Expect(row.Scanner).To(Equal("govulncheck"))
		Expect(row.FixedVersion).To(Equal("v1.2.3"))
	})
})

// A trivy table merges the Status / Installed / Fixed cells across CVEs that
// share one library row: the first CVE carries the values, the rows beneath it
// render those columns blank. Reading a blank cell as an empty FixedVersion
// classifies a fixable advisory as unfixable and parks it — measured
// 2026-12-10, 32 github-update-go records marked CVE-2026-97047
// `"action": "park"` with `fixed_version=` empty while the same row's
// CVE-2026-97044 carried 0.64.0.
var _ = Describe("parseScannerOutput with merged trivy cells", func() {
	// Captured verbatim from a real trivy run — the gate output recorded in
	// Update Go bborbe-github-build-watcher d9e3756.md.
	const capturedMergedRows = "│ golang.org/x/net │ CVE-2026-97044 │ UNKNOWN  │ fixed  │ v0.63.0           │ 0.64.0        │ [x/net/idna, net/http: excessive CPU consumption in IDNA │\n" +
		"│                  │ CVE-2026-97047 │          │        │                   │               │ [http2: avoid O(N^2) in trailer deduplication]           │\n"

	It("inherits the merged parent row's package and fixed version", func() {
		rows := pkg.ParseScannerOutput("trivy", capturedMergedRows)
		Expect(rows).To(HaveLen(2))

		Expect(rows[0].ID).To(Equal("CVE-2026-97044"))
		Expect(rows[0].Package).To(Equal("golang.org/x/net"))
		Expect(rows[0].FixedVersion).To(Equal("0.64.0"))

		// The merged child row: every merged cell is blank on the line.
		Expect(rows[1].ID).To(Equal("CVE-2026-97047"))
		Expect(rows[1].Package).To(Equal("golang.org/x/net"))
		Expect(rows[1].FixedVersion).To(Equal("0.64.0"))
	})

	// A second merged pair with a different library, different ids and a
	// different fixed version, so an implementation that special-cases
	// CVE-2026-97047 — or the x/net row — fails here.
	const constructedMergedRows = "│ golang.org/x/crypto │ CVE-2026-88001 │ HIGH     │ fixed  │ v0.38.0           │ 0.42.0        │ openpgp: weak key derivation                              │\n" +
		"│                     │ CVE-2026-88002 │          │        │                   │               │ openpgp: another weak derivation                          │\n"

	It("inherits for any library, not only the captured one", func() {
		rows := pkg.ParseScannerOutput("trivy", constructedMergedRows)
		Expect(rows).To(HaveLen(2))
		Expect(rows[1].ID).To(Equal("CVE-2026-88002"))
		Expect(rows[1].Package).To(Equal("golang.org/x/crypto"))
		Expect(rows[1].FixedVersion).To(Equal("0.42.0"))
	})

	It("keeps an unfixable advisory empty", func() {
		// A real no-fix row: its package cell and its status cell are both
		// populated (`affected`), only the fixed column is empty. The
		// carry-forward must not fire, or it would invent a patched version.
		rows := pkg.ParseScannerOutput(
			"trivy",
			"│ example.com/lib │ CVE-2026-77001 │ HIGH │ affected │ v1.2.3 │        │ no fix available yet │\n",
		)
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].ID).To(Equal("CVE-2026-77001"))
		Expect(rows[0].Package).To(Equal("example.com/lib"))
		Expect(rows[0].FixedVersion).To(BeEmpty())
	})
})
