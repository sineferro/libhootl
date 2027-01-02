// SPDX-License-Identifier: BSD-3-Clause

package libhootl_test

import (
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// notOnThePage has the constants that are called a maximum and are no choice of a package on how much to take in, each with whose
// number it is, or of what.
var notOnThePage = map[string]string{
	"clock.MaxScale":        "how fast a clock can go",
	"configspace.maxVPD":    "PCI, whose address has 15 bits",
	"credential.maxMarker":  "the length of what stands for a secret",
	"credential.maxWritten": "the escapes of one character",
	"espi.maxAccess":        "the bus",
	"espi.maxFlash":         "the emulator's protocol",
	"espi.maxOOB":           "the emulator's protocol",
	"espi.maxPayload":       "the emulator's protocol",
	"espi.maxTemperature":   "the answer to the firmware",
	"espi.maxWires":         "the emulator's protocol",
	"extern.MaxFrame":       "extern.MaxMessage, as a frame",
	"gqlguard.maxTold":      "how much is told of a refused question",
	"operator.maxTold":      "how much is told of a refused body",
	"httpserver.maxReason":  "the length of a line in the log",
	"hwid.maxWords":         "the spellings of a number",
	"iblink.MaxSize":        "iblink.maxWords, in bytes",
	"inband.maxBlock":       "SMBus",
	"message.maxVersion":    "PLDM",
	"ipmi.MaxChannel":       "IPMI",
	"ipmi.MaxSessions":      "IPMI",
	"ipmi.MaxSOLRetries":    "IPMI",
	"ipmi.maxVLAN":          "Ethernet",
	"pci.maxNode":           "Linux",
	"pci.maxWidth":          "PCI Express",
	"texturl.maxAnnotation": "the length of a word",
	"texturl.maxFilled":     "the length of what stands for a part",
	"texturl.maxPort":       "TCP",
	"records.maxFRU":        "IPMI",
	"records.maxMinute":     "IPMI",
	"records.maxRecord":     "IPMI",
	"records.MaxText":       "IPMI",
	"records.maxUnits":      "IPMI",
	"replace.maxColumn":     "the tools that write dumps",
	"sentrytest.maxRequest": "a fake for tests",
	"replace.maxEntity":     "the length of an escape",
	"rmcp.MaxSOL":           "IPMI",
	"rmcp.MaxSOLData":       "IPMI",
	"snmp.maxBoots":         "SNMP",
	"textpair.maxReading":   "how much of a line may be one value",
	"unixsocket.MaxPath":    "the kernel",
	"wholefile.maxName":     "the file system",
	"vfiouser.maxMessage":   "vfiouser.MaxTransfer, with the head of a message",
}

// The page of the limits has the values of the constants that it names. A row has the value in its second column, and the name,
// with that of its package, in the third.
func TestBounds(t *testing.T) {
	page, err := os.ReadFile("docs/bounds.md")
	if err != nil {
		t.Fatal(err)
	}
	values := constants(t)
	rows := regexp.MustCompile("(?m)^\\|[^|]+\\| ([^|]+) \\| `([a-z]+\\.[A-Za-z]+)`").FindAllStringSubmatch(string(page), -1)
	if len(rows) < 40 {
		t.Errorf("only %d rows name a constant", len(rows))
	}
	named := map[string]bool{}
	for _, row := range rows {
		named[row[2]] = true
	}
	limit := regexp.MustCompile(`^[a-z0-9]+\.[mM]ax[A-Z]`)
	for name := range values {
		if limit.MatchString(name) && named[name] == (notOnThePage[name] != "") {
			t.Errorf("%s is to be either in docs/bounds.md or in notOnThePage, with a reason", name)
		}
	}
	for name := range notOnThePage {
		if values[name] == "" {
			t.Errorf("%s is in notOnThePage, and in no package", name)
		}
	}
	fset := token.NewFileSet()
	units := strings.NewReplacer(" KiB", "<<10", " MiB", "<<20", " s", "*1000000000", " min", "*60000000000",
		"time.Millisecond", "1000000", "time.Second", "1000000000", "time.Minute", "60000000000")
	for _, row := range rows {
		says, err := types.Eval(fset, nil, token.NoPos, units.Replace(row[1]))
		if err != nil {
			t.Errorf("%s: the page says %q, which is no value", row[2], row[1])
			continue
		}
		is, err := types.Eval(fset, nil, token.NoPos, units.Replace(values[row[2]]))
		if err != nil {
			t.Errorf("%s is %q in the sources, which is no value", row[2], values[row[2]])
			continue
		}
		if !constant.Compare(says.Value, token.EQL, is.Value) {
			t.Errorf("%s is %s, and the page says %s", row[2], values[row[2]], row[1])
		}
	}
}

// constants has the text of each value that a constant or a variable of a package is declared with.
func constants(t *testing.T) map[string]string {
	all := map[string]string{}
	err := filepath.WalkDir(".", func(path string, e fs.DirEntry, err error) error {
		if path == "tools" { // another module
			return filepath.SkipDir
		}
		if err != nil || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil || file.Name.Name == "main" {
			return err
		}
		for _, d := range file.Decls {
			group, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, s := range group.Specs {
				v, ok := s.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for k, name := range v.Names {
					if k < len(v.Values) {
						all[file.Name.Name+"."+name.Name] = types.ExprString(v.Values[k])
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}
