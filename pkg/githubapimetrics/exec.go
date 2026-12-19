// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapimetrics

import (
	"context"
	"os/exec"
	"path/filepath"
	"sync"
)

// CommandContext behaves like exec.CommandContext and, when name's base is
// "gh", records one github_api_calls_total increment when the command
// finishes: bucket from BucketFromArgs(args), outcome "success" when the
// command returns no error and "error" otherwise. A non-gh name is passed
// through uncounted.
//
// This is the only place in the module that runs the gh binary through
// exec.CommandContext; every gh call site routes through it.
func CommandContext(ctx context.Context, name string, args ...string) *CountedCmd {
	// #nosec G204 -- binary comes from the caller; gh call sites pass the literal "gh"
	cmd := exec.CommandContext(ctx, name, args...)
	return &CountedCmd{
		Cmd:    cmd,
		gh:     filepath.Base(name) == "gh",
		bucket: BucketFromArgs(args),
	}
}

// CountedCmd is an *exec.Cmd that records one gh invocation when it finishes.
// Dir and Env are the embedded Cmd's fields.
type CountedCmd struct {
	*exec.Cmd
	gh     bool
	bucket string
	once   sync.Once
}

// Output runs the command and records the invocation outcome.
func (c *CountedCmd) Output() ([]byte, error) {
	out, err := c.Cmd.Output()
	c.record(err)
	return out, err
}

// CombinedOutput runs the command and records the invocation outcome.
func (c *CountedCmd) CombinedOutput() ([]byte, error) {
	out, err := c.Cmd.CombinedOutput()
	c.record(err)
	return out, err
}

// Run runs the command and records the invocation outcome.
func (c *CountedCmd) Run() error {
	err := c.Cmd.Run()
	c.record(err)
	return err
}

func (c *CountedCmd) record(err error) {
	c.once.Do(func() {
		if !c.gh {
			return
		}
		rec := Current()
		if rec == nil {
			return
		}
		outcome := outcomeSuccess
		if err != nil {
			outcome = outcomeError
		}
		rec.IncCall(c.bucket, outcome)
	})
}
