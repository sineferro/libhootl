// SPDX-License-Identifier: BSD-3-Clause

// Package release is the logic of the command release.
package release

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// run returns what a program prints. The error has what it said on stderr.
func run(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // to run what the caller names is its purpose
	var said bytes.Buffer
	cmd.Dir, cmd.Stderr = dir, &said
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New(strings.TrimSpace(fmt.Sprintf("%s %s: %v\n%s", name, args[0], err, &said)))
	}
	return strings.TrimRight(string(out), "\n"), nil
}
