// SPDX-License-Identifier: BSD-3-Clause

// Package redfishtest has what tests of Redfish need. Unknown checks a body against its schema. The rest are the bodies of a
// complete Redfish service: DMTF's example of a rack server, with more than 270 resources.
//
// The bodies are files in the source of this package, not a part of the program, so a test can give their directory to anything
// that reads files:
//
//	body, err := os.ReadFile(filepath.Join(redfishtest.Path(redfishtest.Rackmount), "Systems", "index.json"))
//
// The files belong to DMTF, under the BSD licence in testdata/LICENSE.md. Do not change them: other tests read them too.
package redfishtest

import (
	"os"
	"path/filepath"
	"runtime"
)

const (
	// Rackmount is the directory of the example server. The body of /redfish/v1/Systems is in Systems/index.json, that of the
	// service root in index.json, and /redfish/v1/$metadata in $metadata/index.xml.
	Rackmount = "public-rackmount1"
	// AccountSecurity is the file of a message registry.
	AccountSecurity = "registries/AccountSecurity.1.0.2.json"
)

// Path returns the absolute path of Rackmount, AccountSecurity or a file below them. It panics if there is no such file, or if
// the test was built with -trimpath, because then the test does not know where the sources are.
func Path(name string) string {
	_, source, _, _ := runtime.Caller(0)
	at := filepath.Join(filepath.Dir(source), "testdata", filepath.FromSlash(name))
	if _, err := os.Stat(at); err != nil || !filepath.IsAbs(at) {
		panic("redfishtest: no " + name + " beside the sources, or a test built with -trimpath")
	}
	return at
}
