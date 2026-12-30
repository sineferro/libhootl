// SPDX-License-Identifier: BSD-3-Clause

package libhootl_test

import (
	"testing"

	"github.com/sineferro/libhootl/testing/repocheck"
)

// layers has what each package may import of this module, and of the modules in Guarded. It is little, because who takes one
// package is to get few others with it. The clock is below them all.
var layers = repocheck.Layers{
	May: map[string][]string{
		"api/endpoint": {"api/operator", "cli/program", "files/reread", "files/secret", "net/httpserver", "net/listen",
			"net/tlsfiles"},
		"api/eventlog":    {"clock", "clock/duration", "net/httpserver"},
		"api/gqlguard":    {"github.com/graph-gophers/graphql-go/..."},
		"api/operator":    {"api/eventlog", "clock/duration", "github.com/danielgtaylor/huma/v2/..."},
		"api/validity":    {},
		"cli/program":     {"github.com/spf13/cobra", "github.com/spf13/pflag"},
		"cli/yamlfile":    {"files/bounded", "go.yaml.in/yaml/v3"},
		"clock":           {},
		"clock/clocktest": {"clock", "testing"},
		"clock/duration":  {},
		"examples/lamp": {"api/endpoint", "api/eventlog", "api/operator", "cli/program", "cli/yamlfile", "clock",
			"clock/duration", "files/sealed", "github.com/danielgtaylor/huma/v2", "github.com/spf13/cobra"},
		"files/bounded":                    {},
		"files/dirlock":                    {},
		"files/jsondoc":                    {"files/bounded"},
		"files/jsonwalk":                   {"files/bounded"},
		"files/reread":                     {},
		"files/sealed":                     {"files/bounded", "files/wholefile"},
		"files/sealed/sealedtest":          {"clock/duration", "testing", "testing/update"},
		"files/secret":                     {"files/bounded", "files/wholefile"},
		"files/wholefile":                  {},
		"net/httpserver":                   {"clock", "golang.org/x/net/netutil", "net/listen"},
		"net/listen":                       {"clock", "net/unixsocket"},
		"net/rmcp":                         {"files/bounded"},
		"net/rmcp/e2e":                     {},
		"net/rmcp/rmcptest":                {"clock", "net/rmcp"},
		"net/tlscert":                      {"files/bounded"},
		"net/tlsfiles":                     {"clock", "files/reread", "files/secret", "net/tlscert"},
		"net/unixsocket":                   {"clock"},
		"net/wire":                         {"clock", "files/bounded"},
		"pcie/configspace":                 {},
		"pcie/vfiouser":                    {"clock", "net/listen", "pcie/configspace"},
		"process/group":                    {},
		"qemu/devices/espi":                {"clock"},
		"qemu/devices/espi/espitest":       {"testing"},
		"qemu/devices/i2c":                 {"clock"},
		"qemu/devices/ipmi":                {"clock", "qemu/devices/i2c", "qemu/qmp"},
		"qemu/e2e":                         {},
		"qemu/qmp":                         {"clock", "files/jsonwalk"},
		"redfish":                          {"files/jsondoc"},
		"redfish/dmtf":                     {},
		"redfish/dmtf/internal/generate":   {},
		"redfish/redfishtest":              {},
		"redact/credential":                {"golang.org/x/crypto/scrypt", "redact/credential/internal/hook"},
		"testing/await":                    {"testing"},
		"testing/isolate":                  {"net/tlscert", "testing"},
		"testing/memnet":                   {},
		"testing/reference":                {"testing", "testing/update"},
		"testing/repocheck":                {"github.com/yuin/goldmark/...", "golang.org/x/net/html", "testing"},
		"testing/update":                   {},
		"redact/credential/credentialtest": {"redact/credential/internal/hook", "testing"},
		"redact/credential/internal/hook":  {},
	},
	// Of the other projects nothing: they are built on this one. The others are large, and package testing is no part of a
	// program, so few packages may import them. Who takes another package does not get them with it.
	Guarded: []string{"github.com/sineferro", "github.com/danielgtaylor", "github.com/graph-gophers", "github.com/spf13",
		"github.com/yuin", "go.yaml.in", "golang.org/x/crypto", "golang.org/x/net", "testing"},
	ForTests: []string{"clock/clocktest", "files/sealed/sealedtest", "net/rmcp/rmcptest",
		"qemu/devices/espi/espitest", "redact/credential/credentialtest", "redfish/redfishtest", "testing/..."},
}

func TestRepository(t *testing.T) {
	r := repocheck.Open(t, ".", "redfish/redfishtest/testdata", "redfish/dmtf/LICENSE-DMTF.md")
	r.SPDX(t, "BSD-3-Clause")
	r.Links(t)
	r.Reached(t)
	r.Plain(t)
	r.Wrapped(t, 130)
	r.Layers(t, layers)
}
