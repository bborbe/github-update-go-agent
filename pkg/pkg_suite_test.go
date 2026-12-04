// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

//go:generate go run -mod=mod github.com/maxbrunsfeld/counterfeiter/v6 -generate

import (
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/format"
)

func TestSuite(t *testing.T) {
	time.Local = time.UTC
	format.TruncatedDiff = false
	RegisterFailHandler(Fail)
	suiteConfig, reporterConfig := GinkgoConfiguration()
	suiteConfig.Timeout = 120 * time.Second
	RunSpecs(t, "Pkg Suite", suiteConfig, reporterConfig)
}

// taskIdentifierLine matches the `task_identifier:` line of a fixture's
// frontmatter, whatever value it currently carries.
var taskIdentifierLine = regexp.MustCompile(`(?m)^task_identifier:.*$`)

// uniqueTaskMD makes a fixture's task_identifier unique to the running spec.
//
// setupWorkdir derives the clone workdir from task_identifier and RemoveAlls it
// unconditionally (pkg/steps_planning.go), so a fixture constant shared by many
// specs resolves them all to one /tmp path and they destroy each other's clone.
// Serial execution cannot lose that race; Ginkgo's spec-level parallelism
// (`ginkgo -procs=N`) can, which is what made these specs fail nondeterministically.
// Keying the identifier to the spec's own file:line gives every spec its own
// workdir while keeping the identifier deterministic across runs.
//
// The identifier must be a canonical UUID: execution validates it with
// resolveTaskIdentifier and fails closed otherwise, because the `Task:` line in
// the PR body only binds a PR to a task when it carries one. A readable
// `file.go-123` slug would fail that validation in every execution spec, so the
// slug is hashed into a UUIDv5 instead — same per-spec uniqueness, right shape.
func uniqueTaskMD(md string) string {
	return taskIdentifierLine.ReplaceAllString(md, "task_identifier: "+specTaskID())
}

// specTaskID is this spec's deterministic UUIDv5 identifier.
func specTaskID() string {
	spec := CurrentSpecReport()
	return uuid.NewSHA1(
		uuid.NameSpaceDNS,
		[]byte(spec.FileName()+"-"+strconv.Itoa(spec.LineNumber())),
	).String()
}
