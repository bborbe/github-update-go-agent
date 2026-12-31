// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapimetrics_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// moduleRoot walks up from the test's working directory to the directory
// holding go.mod.
func moduleRoot() string {
	dir, err := os.Getwd()
	Expect(err).NotTo(HaveOccurred())
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		Expect(parent).NotTo(Equal(dir), "go.mod not found above %s", dir)
		dir = parent
	}
}

// isGhCommandContextCall reports whether call is exec.CommandContext with the
// string literal "gh" as its binary argument.
func isGhCommandContextCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "CommandContext" {
		return false
	}
	ident, ok := sel.X.(*ast.Ident)
	if !ok || ident.Name != "exec" {
		return false
	}
	if len(call.Args) < 2 {
		return false
	}
	lit, ok := call.Args[1].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false
	}
	value, err := strconv.Unquote(lit.Value)
	if err != nil {
		return false
	}
	return filepath.Base(value) == "gh"
}

var _ = Describe("gh exec sites", func() {
	It("routes every gh exec call through the counting wrapper", func() {
		root := moduleRoot()
		wrapperFile := filepath.Join(root, "pkg", "githubapimetrics", "exec.go")
		var violations []string

		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				switch entry.Name() {
				case ".git", "vendor", "mocks", "testdata":
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			if path == wrapperFile {
				return nil
			}
			fset := token.NewFileSet()
			file, parseErr := parser.ParseFile(fset, path, nil, 0)
			if parseErr != nil {
				return parseErr
			}
			ast.Inspect(file, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				if isGhCommandContextCall(call) {
					rel, relErr := filepath.Rel(root, path)
					if relErr != nil {
						rel = path
					}
					violations = append(violations, rel)
				}
				return true
			})
			return nil
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(
			violations,
		).To(BeEmpty(), "exec.CommandContext with the gh binary outside the wrapper")
	})

	DescribeTable("routes each known gh call site through the counting wrapper",
		func(relPath string, want int) {
			data, err := os.ReadFile(filepath.Join(moduleRoot(), relPath))
			Expect(err).NotTo(HaveOccurred())
			Expect(strings.Count(string(data), "githubapimetrics.CommandContext(")).To(Equal(want))
		},
		// All five gh operations in pkg/gh_cli.go route through one runGh
		// helper, which is the single CommandContext call site there.
		Entry("pkg/gh_cli.go", "pkg/gh_cli.go", 1),
		Entry("pkg/installation_scope.go", "pkg/installation_scope.go", 1),
		Entry("pkg/githubauth/github_auth_setup.go", "pkg/githubauth/github_auth_setup.go", 1),
	)
})
