// SPDX-License-Identifier: BSD-3-Clause

//go:build !linux

package tap

import "os"

// Open fails with ErrNoTaps.
func Open(string) (*os.File, error) { return nil, ErrNoTaps }

// Check fails with ErrNoTaps.
func Check(string) error { return ErrNoTaps }
