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
		"api/client": {"clock", "clock/duration", "files/bounded"},
		"api/driven": {"clock", "clock/duration"},
		"api/ended":  {"clock/duration"},
		"api/endpoint": {"api/operator", "cli/exitcode", "files/reread", "files/secret", "net/httpserver", "net/listen",
			"net/tlsfiles"},
		"api/eventlog":      {"clock", "clock/duration", "net/httpserver"},
		"api/gqlcall":       {"api/gqlguard", "api/operator", "github.com/danielgtaylor/huma/v2"},
		"api/gqlguard":      {"github.com/graph-gophers/graphql-go/..."},
		"api/operator":      {"api/eventlog", "clock/duration", "github.com/danielgtaylor/huma/v2/..."},
		"api/validity":      {},
		"cli/exitcode":      {},
		"cli/program":       {"cli/exitcode", "github.com/spf13/cobra", "github.com/spf13/pflag"},
		"clock":             {},
		"clock/clocktest":   {"clock", "testing"},
		"clock/duration":    {},
		"cmd/release":       {"cli/exitcode", "cli/program", "github.com/spf13/cobra", "internal/release"},
		"cmd/timings":       {"cli/exitcode", "cli/program", "clock", "github.com/spf13/cobra", "internal/timings", "net/sentry"},
		"encoding/cpio":     {},
		"encoding/jsondoc":  {"files/bounded"},
		"encoding/jsonwalk": {"files/bounded"},
		"encoding/numbered": {},
		"examples/lamp": {"api/endpoint", "api/eventlog", "api/operator", "cli/exitcode", "cli/program", "clock",
			"clock/duration", "files/sealed", "files/yamlfile", "process/watch", "github.com/danielgtaylor/huma/v2",
			"github.com/spf13/cobra"},
		"files/bounded":           {},
		"files/dirlock":           {},
		"files/reread":            {},
		"files/sealed":            {"files/bounded", "files/wholefile"},
		"files/sealed/sealedtest": {"clock/duration", "testing", "testing/update"},
		"files/secret":            {"files/bounded", "files/wholefile"},
		"files/wholefile":         {},
		"files/yamlfile":          {"files/bounded", "go.yaml.in/yaml/v3"},
		"firmware/fdt":            {},
		"firmware/ubootenv":       {},
		"hwid":                    {},
		"internal/playaction":     {"go.yaml.in/yaml/v3"},
		"internal/release":        {},
		"internal/timings":        {"files/bounded"},
		"ipmi":                    {},
		"ipmi/records":            {"ipmi"},
		"ipmi/sel":                {},
		"net/httpserver":          {"clock", "net/listen"},
		"net/iblink":              {},
		"net/listen":              {"clock", "net/unixsocket"},
		"net/rmcp":                {"files/bounded", "ipmi"},
		"net/rmcp/e2e":            {},
		"net/rmcp/rmcptest":       {"clock", "ipmi", "net/rmcp"},
		"net/sentry":              {"github.com/getsentry/sentry-go", "process/crash"},
		"net/sentry/sentrytest":   {"testing"},
		"net/snmp":                {"clock"},
		"net/snmp/e2e":            {},
		"net/tap":                 {},
		"net/tlscert":             {"files/bounded"},
		"net/tlsfiles":            {"clock", "files/reread", "files/secret", "net/tlscert"},
		"net/unixsocket":          {"clock"},
		"net/wire":                {"clock", "files/bounded"},
		"pcie/configspace":        {},
		"pcie/pci":                {},
		"pcie/vfiouser":           {"clock", "net/listen", "pcie/configspace"},
		"process/caught":          {"process/crash"},
		"process/crash":           {},
		"process/group":           {},
		"process/watch": {"api/client", "api/ended", "cli/exitcode", "cli/program", "clock", "clock/duration",
			"files/bounded", "files/secret", "net/listen", "net/sentry", "process/caught", "process/crash"},
		"qemu/child":                 {"clock", "process/group", "qemu/qmp"},
		"qemu/devices/espi":          {"clock"},
		"qemu/devices/espi/espitest": {"testing"},
		"qemu/devices/i2c":           {"clock"},
		"qemu/devices/inband": {"clock", "ipmi", "qemu/devices/i2c", "qemu/devices/inband/internal/extern",
			"qemu/qmp"},
		"qemu/devices/inband/internal/extern": {},
		"qemu/devices/inband/inbandtest":      {"ipmi", "qemu/devices/inband/internal/extern", "testing"},
		"qemu/devices/pldm": {"clock", "qemu/devices/i2c", "qemu/devices/pldm/internal/mctp",
			"qemu/devices/pldm/internal/message"},
		"qemu/devices/spi":                   {},
		"qemu/devices/pldm/internal/mctp":    {"qemu/devices/i2c"},
		"qemu/devices/pldm/internal/message": {},
		"qemu/e2e":                           {},
		"qemu/qemutest":                      {"process/group", "qemu/child", "testing", "testing/isolate"},
		"qemu/qmp":                           {"clock", "encoding/jsonwalk"},
		"redfish":                            {"encoding/jsondoc"},
		"redfish/dmtf":                       {},
		"redfish/dmtf/internal/generate":     {},
		"redfish/service":                    {"clock", "encoding/jsondoc", "redfish", "redfish/dmtf"},
		"redfish/redfishtest":                {"encoding/jsondoc", "redfish", "redfish/dmtf"},
		"redact/credential":                  {"golang.org/x/crypto/scrypt", "redact/credential/internal/hook", "redact/texturl"},
		"redact/replace": {"hwid", "redact/credential", "redact/textpair", "redact/textset",
			"redact/texturl"},
		"redact/textform":                  {"hwid"},
		"redact/textpair":                  {"redact/credential", "redact/textset"},
		"redact/textset":                   {},
		"redact/texturl":                   {},
		"testing/await":                    {"testing"},
		"testing/isolate":                  {"net/tlscert", "testing"},
		"testing/memnet":                   {},
		"testing/reference":                {"testing", "testing/update"},
		"testing/update":                   {},
		"redact/credential/credentialtest": {"redact/credential/internal/hook", "testing"},
		"redact/credential/internal/hook":  {},
		"testing/repocheck": {"github.com/yuin/goldmark/...", "go.yaml.in/yaml/v3", "golang.org/x/net/html",
			"testing"},
	},
	// Of the other projects nothing: they are built on this one. The others are large, and package testing is no part of a
	// program, so few packages may import them. Who takes another package does not get them with it.
	Guarded: []string{"github.com/sineferro", "github.com/getsentry", "github.com/danielgtaylor", "github.com/graph-gophers",
		"github.com/spf13", "github.com/yuin", "go.yaml.in", "golang.org/x/crypto", "golang.org/x/net", "testing"},
	ForTests: []string{"clock/clocktest", "files/sealed/sealedtest", "net/rmcp/rmcptest", "net/sentry/sentrytest",
		"qemu/devices/espi/espitest", "qemu/devices/inband/inbandtest", "qemu/qemutest", "redact/credential/credentialtest",
		"redfish/redfishtest", "testing/..."},
}

func TestRepository(t *testing.T) {
	r := repocheck.Open(t, ".", "redfish/redfishtest/testdata", "redfish/dmtf/LICENSE-DMTF.md",
		"tools") // a module of its own, with a test of its own
	r.SPDX(t, "BSD-3-Clause")
	r.Links(t)
	r.Reached(t)
	r.Plain(t)
	r.Wrapped(t, 130)
	r.Layers(t, layers)
	r.Workflows(t, repocheck.Workflows{
		Skip: map[string]string{
			"release.yml": "it only publishes a release",
		},
		Except: map[string]string{
			"make e2e":     "it needs a QEMU, ipmitool and net-snmp",
			"make profile": "it measures and judges nothing",
			"sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0": "it sets up the runner",
			"fetch QEMU":                      "it sets up the runner",
			"install ipmitool and net-snmp":   "it sets up the runner",
			"both run in a step after theirs": "it needs what GitHub started for the job",
		},
		RollUp: "verdict",
	})
}
