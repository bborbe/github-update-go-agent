// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/github-update-go-agent/pkg"
)

var _ = Describe("ensureChangelog", func() {
	var (
		ctx       context.Context
		workdir   string
		baseGoMod []byte
	)

	BeforeEach(func() {
		ctx = context.Background()
		var err error
		workdir, err = os.MkdirTemp("", "changelog-*")
		Expect(err).To(BeNil())
		baseGoMod = []byte(
			"module example.com/x\n\ngo 1.26.6\n\nrequire (\n\tgithub.com/foo/bar v1.2.0\n\tgithub.com/baz/qux v0.3.1\n)\n",
		)
	})

	AfterEach(func() {
		Expect(os.RemoveAll(workdir)).To(Succeed())
	})

	writeGoMod := func(content string) {
		Expect(os.WriteFile(filepath.Join(workdir, "go.mod"), []byte(content), 0o600)).To(Succeed())
	}

	readChangelog := func() string {
		b, err := os.ReadFile(filepath.Join(workdir, "CHANGELOG.md"))
		Expect(err).To(BeNil())
		return string(b)
	}

	Context("when CHANGELOG.md does not exist", func() {
		BeforeEach(func() {
			// go.mod with a bumped bar version + a go-directive bump.
			writeGoMod(
				"module example.com/x\n\ngo 1.26.7\n\nrequire (\n\tgithub.com/foo/bar v1.3.0\n\tgithub.com/baz/qux v0.3.1\n)\n",
			)
		})

		It("creates the file with the canonical preamble before ## Unreleased", func() {
			result, err := pkg.EnsureChangelog(ctx, workdir, baseGoMod)
			Expect(err).To(BeNil())
			Expect(result.Created).To(BeTrue())
			content := readChangelog()
			Expect(content).To(HavePrefix("# Changelog\n"))
			// Preamble must precede ## Unreleased (rule changelog/preamble-frozen).
			Expect(
				strings.Index(content, "Please choose versions by [Semantic Versioning]"),
			).To(BeNumerically(">", 0))
			Expect(
				strings.Index(content, "## Unreleased"),
			).To(BeNumerically(">", strings.Index(content, "PATCH version")))
		})

		It("writes a chore: bullet naming the actually-bumped modules", func() {
			result, err := pkg.EnsureChangelog(ctx, workdir, baseGoMod)
			Expect(err).To(BeNil())
			Expect(
				result.Bullet,
			).To(Equal("- chore: update Go to 1.26.7 and github.com/foo/bar to v1.3.0"))
			content := readChangelog()
			Expect(
				content,
			).To(ContainSubstring("- chore: update Go to 1.26.7 and github.com/foo/bar to v1.3.0"))
		})

		It("leaves the unchanged module out of the bullet", func() {
			result, err := pkg.EnsureChangelog(ctx, workdir, baseGoMod)
			Expect(err).To(BeNil())
			Expect(result.Bullet).NotTo(ContainSubstring("github.com/baz/qux"))
		})
	})

	Context("when CHANGELOG.md exists with an empty ## Unreleased section", func() {
		BeforeEach(func() {
			writeGoMod(
				"module example.com/x\n\ngo 1.26.6\n\nrequire (\n\tgithub.com/foo/bar v1.3.0\n\tgithub.com/baz/qux v0.3.1\n)\n",
			)
			Expect(os.WriteFile(
				filepath.Join(workdir, "CHANGELOG.md"),
				[]byte("# Changelog\n\n## Unreleased\n\n## v0.2.0\n\n- fix: something\n"),
				0o600,
			)).To(Succeed())
		})

		It("inserts the bullet inside the existing ## Unreleased section", func() {
			result, err := pkg.EnsureChangelog(ctx, workdir, baseGoMod)
			Expect(err).To(BeNil())
			Expect(result.Created).To(BeFalse())
			content := readChangelog()
			Expect(
				content,
			).To(ContainSubstring("## Unreleased\n\n- chore: update github.com/foo/bar to v1.3.0\n\n## v0.2.0"))
		})

		It("never inserts ## Unreleased above the preamble", func() {
			_, err := pkg.EnsureChangelog(ctx, workdir, baseGoMod)
			Expect(err).To(BeNil())
			content := readChangelog()
			Expect(strings.Index(content, "# Changelog")).To(Equal(0))
			Expect(
				strings.Index(content, "## Unreleased"),
			).To(BeNumerically(">", strings.Index(content, "PATCH version")))
		})
	})

	Context("when CHANGELOG.md exists without any ## Unreleased section", func() {
		BeforeEach(func() {
			writeGoMod(
				"module example.com/x\n\ngo 1.26.6\n\nrequire (\n\tgithub.com/foo/bar v1.3.0\n)\n",
			)
			Expect(os.WriteFile(
				filepath.Join(workdir, "CHANGELOG.md"),
				[]byte(
					"# Changelog\n\nPlease choose versions by [Semantic Versioning](http://semver.org/).\n\n## v0.1.0\n\n- fix: initial\n",
				),
				0o600,
			)).To(Succeed())
		})

		It("inserts ## Unreleased after the preamble, above the newest version", func() {
			_, err := pkg.EnsureChangelog(ctx, workdir, baseGoMod)
			Expect(err).To(BeNil())
			content := readChangelog()
			Expect(
				content,
			).To(ContainSubstring("## Unreleased\n\n- chore: update github.com/foo/bar to v1.3.0\n\n## v0.1.0"))
			Expect(
				strings.Index(content, "## Unreleased"),
			).To(BeNumerically(">", strings.Index(content, "PATCH version")))
		})
	})

	Context("when the ## Unreleased section already has a conventional-prefix bullet", func() {
		BeforeEach(func() {
			writeGoMod(
				"module example.com/x\n\ngo 1.26.6\n\nrequire (\n\tgithub.com/foo/bar v1.3.0\n)\n",
			)
			Expect(os.WriteFile(
				filepath.Join(workdir, "CHANGELOG.md"),
				[]byte(
					"# Changelog\n\n## Unreleased\n\n- chore: update github.com/foo/bar to v1.3.0\n\n## v0.1.0\n",
				),
				0o600,
			)).To(Succeed())
		})

		It("leaves the file untouched", func() {
			before := readChangelog()
			result, err := pkg.EnsureChangelog(ctx, workdir, baseGoMod)
			Expect(err).To(BeNil())
			Expect(result.Bullet).To(BeEmpty())
			Expect(readChangelog()).To(Equal(before))
		})
	})

	Context("when the ## Unreleased section has only an unprefixed bullet", func() {
		BeforeEach(func() {
			writeGoMod(
				"module example.com/x\n\ngo 1.26.6\n\nrequire (\n\tgithub.com/foo/bar v1.3.0\n)\n",
			)
			Expect(os.WriteFile(
				filepath.Join(workdir, "CHANGELOG.md"),
				[]byte("# Changelog\n\n## Unreleased\n\n- update dependencies\n\n## v0.1.0\n"),
				0o600,
			)).To(Succeed())
		})

		It("appends a conventional-prefix bullet", func() {
			result, err := pkg.EnsureChangelog(ctx, workdir, baseGoMod)
			Expect(err).To(BeNil())
			Expect(result.Bullet).To(Equal("- chore: update github.com/foo/bar to v1.3.0"))
			Expect(
				readChangelog(),
			).To(ContainSubstring("- chore: update github.com/foo/bar to v1.3.0"))
		})
	})

	Context("when the update changed no go.mod requirement versions", func() {
		BeforeEach(func() {
			writeGoMod(
				"module example.com/x\n\ngo 1.26.6\n\nrequire (\n\tgithub.com/foo/bar v1.2.0\n)\n",
			)
		})

		It("falls back to the generic dependency bullet", func() {
			result, err := pkg.EnsureChangelog(ctx, workdir, baseGoMod)
			Expect(err).To(BeNil())
			Expect(result.Bullet).To(Equal("- chore: update go module dependencies"))
		})
	})
})

var _ = Describe("CommitSubject", func() {
	var (
		ctx       context.Context
		workdir   string
		baseGoMod []byte
	)

	BeforeEach(func() {
		ctx = context.Background()
		var err error
		workdir, err = os.MkdirTemp("", "commit-subject-*")
		Expect(err).To(BeNil())
		baseGoMod = []byte(
			"module example.com/x\n\ngo 1.26.6\n\nrequire (\n\tgithub.com/foo/bar v1.2.0\n\tgithub.com/baz/qux v0.3.1\n)\n",
		)
	})

	AfterEach(func() {
		Expect(os.RemoveAll(workdir)).To(Succeed())
	})

	writeGoMod := func(content string) {
		Expect(os.WriteFile(filepath.Join(workdir, "go.mod"), []byte(content), 0o600)).To(Succeed())
	}

	It("returns a conventional fix: subject naming the module and to-version", func() {
		writeGoMod(
			"module example.com/x\n\ngo 1.26.6\n\nrequire (\n\tgithub.com/foo/bar v1.3.0\n\tgithub.com/baz/qux v0.3.1\n)\n",
		)
		subject, err := pkg.CommitSubject(ctx, workdir, baseGoMod)
		Expect(err).To(BeNil())
		Expect(subject).To(Equal("fix: update github.com/foo/bar to v1.3.0"))
	})

	It("names the Go directive bump and every bumped module", func() {
		writeGoMod(
			"module example.com/x\n\ngo 1.26.7\n\nrequire (\n\tgithub.com/foo/bar v1.3.0\n\tgithub.com/baz/qux v0.3.1\n)\n",
		)
		subject, err := pkg.CommitSubject(ctx, workdir, baseGoMod)
		Expect(err).To(BeNil())
		Expect(
			subject,
		).To(Equal("fix: update Go to 1.26.7, github.com/foo/bar to v1.3.0"))
	})

	It("caps a multi-module sweep at the subject limit and counts the dropped items", func() {
		var baseReqs, workReqs strings.Builder
		for i := 0; i < 12; i++ {
			fmt.Fprintf(&baseReqs, "\tgithub.com/example/module%02d v1.0.0\n", i)
			fmt.Fprintf(&workReqs, "\tgithub.com/example/module%02d v1.1.0\n", i)
		}
		writeGoMod(
			"module example.com/x\n\ngo 1.26.6\n\nrequire (\n" + workReqs.String() + ")\n",
		)
		subject, err := pkg.CommitSubject(
			ctx,
			workdir,
			[]byte("module example.com/x\n\ngo 1.26.6\n\nrequire (\n"+baseReqs.String()+")\n"),
		)
		Expect(err).To(BeNil())
		Expect(len(subject)).To(BeNumerically("<=", 200))
		Expect(subject).To(HavePrefix("fix: update github.com/example/module00 to v1.1.0"))
		Expect(subject).To(HaveSuffix(" more)"))
		Expect(subject).NotTo(ContainSubstring("module11"))
	})

	It("falls back to the generic fix: subject when nothing moved", func() {
		writeGoMod(
			"module example.com/x\n\ngo 1.26.6\n\nrequire (\n\tgithub.com/foo/bar v1.2.0\n)\n",
		)
		subject, err := pkg.CommitSubject(ctx, workdir, baseGoMod)
		Expect(err).To(BeNil())
		Expect(subject).To(Equal("fix: update go module dependencies"))
	})

	It("falls back to the generic fix: subject when the workdir has no go.mod", func() {
		subject, err := pkg.CommitSubject(ctx, workdir, baseGoMod)
		Expect(err).To(BeNil())
		Expect(subject).To(Equal("fix: update go module dependencies"))
	})
})

var _ = Describe("FromCommitsChangelog", func() {
	ctx := context.Background()
	cfg := []byte("release:\n  autoRelease: true\nchangelog: from-commits\n")
	noHeading := []byte("# Changelog\n\n## v0.1.0\n\n- fix: old\n")
	withHeading := []byte("# Changelog\n\n## Unreleased\n\n- fix: pending\n\n## v0.1.0\n")

	It("is true for a from-commits repo with no ## Unreleased heading", func() {
		Expect(pkg.FromCommitsChangelog(ctx, cfg, noHeading)).To(BeTrue())
	})

	It("is false when the repo still carries a ## Unreleased heading", func() {
		Expect(pkg.FromCommitsChangelog(ctx, cfg, withHeading)).To(BeFalse())
	})

	It("is false without the marker (hand-written default)", func() {
		Expect(
			pkg.FromCommitsChangelog(ctx, []byte("release:\n  autoRelease: true\n"), noHeading),
		).To(BeFalse())
	})

	It("is false when the config is absent", func() {
		Expect(pkg.FromCommitsChangelog(ctx, nil, noHeading)).To(BeFalse())
	})

	It("is false when the config is unparseable (falls back to hand-written)", func() {
		Expect(
			pkg.FromCommitsChangelog(ctx, []byte("changelog: [unterminated\n"), noHeading),
		).To(BeFalse())
	})

	It("is false on a cancelled context (falls back to the hand-written path)", func() {
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		Expect(pkg.FromCommitsChangelog(cancelled, cfg, noHeading)).To(BeFalse())
	})
})
