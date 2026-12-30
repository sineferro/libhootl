// SPDX-License-Identifier: BSD-3-Clause

// Package hook holds the settings of package credential that only package credentialtest changes. It is internal, so that no
// program can change them without an import of credentialtest.
package hook

// N is the cost of a key: scrypt's parameter N. It is this high to make each guess at a password expensive.
var N = 1 << 15

// Read is called with the number of bytes that credential reads, and Stretched each time that it makes a key. Both are nil
// outside of tests.
var (
	Read      func(bytes int)
	Stretched func()
)
