// SPDX-License-Identifier: BSD-3-Clause

//go:build !linux

package isolate

// Loopback returns 127.0.0.1 with port 0. On Linux it returns a host that no other listener has. Other systems have only
// 127.0.0.1, unless somebody sets up more addresses.
func Loopback() string { return "127.0.0.1:0" }
