// SPDX-License-Identifier: BSD-3-Clause

package dmtf

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	for name, want := range map[string]struct{ property, word bool }{
		"AccessKey": {true, true}, "PasswordExpiration": {true, true}, "Oem": {true, true}, "@odata.id": {true, true},
		"#ComputerSystem.Reset": {true, true}, "GracefulShutdown": {false, true}, "UseLocalKey": {false, true},
		"=GracefulShutdown": {}, "oem": {}, "NoSuchName": {}, "": {}, "#": {}, "2026.2": {},
	} {
		if p, w := Properties().Has(name), Words().Has(name); p != want.property || w != want.word {
			t.Errorf("%q: a property %v, a word %v; want %+v", name, p, w, want)
		}
	}
	if !Properties().HasFold("SERIALnumber") || Properties().HasFold("gracefulshutdown") || !Words().HasFold("gracefulshutdown") {
		t.Error("a name in another case is not found, or a value is a property")
	}
	n := 0
	for name := range Properties().All() {
		if n++; !Properties().Has(name) {
			t.Errorf("All gives %q, which is not in the set", name)
		}
	}
	if n < 3000 {
		t.Errorf("All gives %d names", n)
	}
	var none Names
	if none.Has("Oem") || none.HasFold("Oem") {
		t.Error("the zero value has a name")
	}
}

func TestReadOnly(t *testing.T) {
	const system, chassis = "#ComputerSystem.v1_25_0.ComputerSystem", "#Chassis.v1_27_0.Chassis"
	const readOnly, writable, unknown = "read-only", "writable", "unknown"
	for _, c := range []struct{ odataType, pointer, want string }{
		{system, "/PowerState", readOnly},
		{system, "/Boot/BootOptions", readOnly},
		{system, "/Boot/BootOptions/@odata.id", readOnly},
		{system, "/Status/Health", readOnly},
		{system, "/Boot/BootSourceOverrideTarget", writable},
		{system, "/Boot/BootOrder", writable},
		{system, "/Boot", writable},
		{system, "/Boot/BootOrder/0", unknown},
		{system, "/Oem", writable},
		{system, "/Oem/Vendor", unknown},
		{system, "/NoSuchProperty", unknown},
		{system, "/PowerStateX", unknown},
		{system, "=/Boot", unknown},
		{system, "", unknown},
		{system, "PowerState", unknown},
		{"ComputerSystem.v1_25_0.ComputerSystem", "/PowerState", readOnly},
		{"#ComputerSystem.v1_0_0.ComputerSystem", "/PowerState", readOnly},
		{"#ComputerSystem.v1_0_0.ComputerSystem", "/LastResetTime", unknown},
		{"#ComputerSystem.v1_99_0.ComputerSystem", "/PowerState", unknown},
		{"#ComputerSystem.v1_25.ComputerSystem", "/PowerState", unknown},
		{"#ComputerSystem.v1_25_x.ComputerSystem", "/PowerState", unknown},
		{"#ComputerSystem.v1_25_0", "/PowerState", unknown},
		{"#ComputerSystem.ComputerSystem", "/PowerState", unknown},
		{"#NoSuchSchema.v1_0_0.NoSuchSchema", "/Id", unknown},
		{"", "/PowerState", unknown},
		{"#Bios.v1_3_0.Bios", "/Attributes", writable},
		{"#Bios.v1_3_0.Bios", "/Attributes/QuietBoot", unknown},
		{"#VirtualMedia.v1_7_0.VirtualMedia", "/ConnectedVia", readOnly},
		{"#VirtualMedia.v1_7_0.VirtualMedia", "/Image", writable},
		// These refer to types in a file whose name has a dash in it.
		{system, "/@odata.id", readOnly},
		{system, "/@odata.type", readOnly},
		{system, "/@odata.etag", readOnly},
		{system, "/Links/Chassis@odata.count", readOnly},
		// These refer to a list of the versions of a type.
		{chassis, "/Location", writable},
		{chassis, "/Location/PartLocation/ServiceLabel", readOnly},
		{chassis, "/Location/PostalAddress/City", writable},
		{"#PCIeDevice.v1_19_0.PCIeDevice", "/PCIeInterface/LanesInUse", readOnly},
		// The first versions have the type of Links in the property.
		{"#Chassis.v1_0_0.Chassis", "/Links/ComputerSystems@odata.count", readOnly},
		// Description became read-only with an erratum of each version.
		{"#Manager.v1_0_2.Manager", "/Description", writable},
		{"#Manager.v1_0_3.Manager", "/Description", readOnly},
		{"#Manager.v1_1_0.Manager", "/Description", writable},
		{"#Manager.v1_1_1.Manager", "/Description", readOnly},
		// This version was never published.
		{"#AccountService.v1_0_1.AccountService", "/Accounts", unknown},
		{"#AccountService.v1_0_2.AccountService", "/Accounts", readOnly},
	} {
		marked, known := ReadOnly(c.odataType, c.pointer)
		if got := map[[2]bool]string{{true, true}: readOnly, {false, true}: writable, {}: unknown}[[2]bool{marked, known}]; got !=
			c.want {
			t.Errorf("ReadOnly(%q, %q) = %v, %v, want %s", c.odataType, c.pointer, marked, known, c.want)
		}
	}
}

// FuzzReadOnly checks that all in a read-only object is read-only, whatever a service sends.
func FuzzReadOnly(f *testing.F) {
	f.Add("#ComputerSystem.v1_25_0.ComputerSystem", "/PowerState", "x")
	f.Add("#Manager.v1_0_2.Manager", "/Description", "")
	f.Add("#.v._.", "/", "/")
	f.Fuzz(func(t *testing.T, odataType, pointer, name string) {
		got, known := ReadOnly(odataType, pointer)
		if got && !known {
			t.Errorf("%q of %q is read-only and not known", pointer, odataType)
		}
		if inner, _ := ReadOnly(odataType, pointer+"/"+name); got && !inner {
			t.Errorf("%q of %q is read-only, but not %q in it", pointer, odataType, name)
		}
	})
}

func TestBaseMessage(t *testing.T) {
	m, ok := BaseMessage("PropertyValueNotInList")
	want := Message{Severity: "Warning",
		Text: "The value '%1' for the property '%2' is not in the list of acceptable values.",
		Resolution: "Choose a value from the enumeration list that the implementation can support and resubmit the request " +
			"if the operation failed."}
	if !ok || m != want {
		t.Errorf("BaseMessage = %+v, %v; want %+v", m, ok, want)
	}
	if m, ok := BaseMessage("NoSuchMessage"); ok || m != (Message{}) {
		t.Errorf("a message that the registry lacks = %+v, %v", m, ok)
	}
	if got := m.Fill("%2", "Speed"); got != "The value '%2' for the property 'Speed' is not in the list of acceptable values." {
		t.Errorf("Fill = %q", got)
	}
	if got := (Message{Text: "%1 %10 %2"}).Fill("a", "", "", "", "", "", "", "", "", "j"); got != "a j " {
		t.Errorf("Fill with ten arguments = %q", got)
	}
}

func TestEvents(t *testing.T) {
	e, ok := SensorEvent("ReadingAboveUpperCriticalThreshold")
	if !ok || e.ID != "SensorEvent.1.2.ReadingAboveUpperCriticalThreshold" || e.Severity != "Critical" {
		t.Errorf("SensorEvent = %+v, %v", e, ok)
	}
	want := "Sensor 'S' reading of 95.0 (Cel) is above the 90 upper critical threshold."
	if got := e.Fill("S", "95.0", "Cel", "90"); got != want {
		t.Errorf("Fill = %q, want %q", got, want)
	}
	if e, ok := ResourceEvent("ResourceStatusChangedOK"); !ok || e.ID != "ResourceEvent.1.5.ResourceStatusChangedOK" ||
		e.Severity != "OK" {
		t.Errorf("ResourceEvent = %+v, %v", e, ok)
	}
	for name, of := range map[string]func(string) (Event, bool){"ResourceStatusChangedOK": SensorEvent, "": SensorEvent,
		"SensorRestored": ResourceEvent, "1.5.ResourceStatusChangedOK": ResourceEvent} {
		if e, ok := of(name); ok || e != (Event{}) {
			t.Errorf("%q is a message of the other registry: %+v", name, e)
		}
	}
}

// TestData checks that nobody changed the files by hand, and that all of a file is read.
func TestData(t *testing.T) {
	for name, file := range map[string]string{"names.txt": namesFile, "properties.txt": propertiesFile,
		"messages.txt": messagesFile, "events.txt": eventsFile} {
		_, rest, _ := strings.Cut(file, "\n# sha256 of the lines below: ")
		sum, body, _ := strings.Cut(rest, "\n")
		if got := sha256.Sum256([]byte(body)); hex.EncodeToString(got[:]) != sum {
			t.Errorf("%s is not as the generator wrote it", name)
		}
	}
	versions, readOnly, writable := 0, 0, 0
	for _, s := range readSchemas(propertiesFile) {
		versions += len(s.versions)
		for v := range s.versions {
			for _, r := range s.readOnly {
				if within(v, r) {
					readOnly++
				}
			}
			for _, r := range s.writable {
				if within(v, r) {
					writable++
				}
			}
		}
	}
	// Counted from the schemas themselves, not from the file.
	if versions != 6770 || readOnly != 216162 || writable != 230428 {
		t.Errorf("%d versions of schemas with %d read-only and %d other properties, want 6770 with 216162 and 230428", versions,
			readOnly, writable)
	}
	Words()
	BaseMessage("")
	if p, w, m := len(names.properties.exact), len(names.words.exact), len(messages.byID); p < 3000 || w <= p || m != 125 {
		t.Errorf("%d properties, %d words and %d messages", p, w, m)
	}
	SensorEvent("")
	if n := len(events.byName); n != 49 {
		t.Errorf("%d messages of events, want 19 of sensors and 30 of resources", n)
	}
}

// TestDataIsLeftOut checks that a program has only the data that it asks for.
func TestDataIsLeftOut(t *testing.T) {
	marks := map[string]string{"names": "\nPasswordExpiration\n", "properties": "\n/PowerState 1.",
		"messages": "PropertyValueNotInList\t", "events": "SensorEvent.1.2.SensorRestored\t"}
	for call, has := range map[string]string{"dmtf.Message{}.Fill()": "", "dmtf.Words().Has(``)": "names",
		"dmtf.ReadOnly(``, ``)": "properties", "dmtf.BaseMessage(``)": "messages", "dmtf.SensorEvent(``)": "events",
		"dmtf.ResourceEvent(``)": "events"} {
		dir := t.TempDir()
		source := "package main\n\nimport \"github.com/sineferro/libhootl/redfish/dmtf\"\n\nfunc main() { " + call + " }\n"
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(dir, "program")
		build := exec.CommandContext(t.Context(), "go", "build", "-o", out, filepath.Join(dir, "main.go"))
		if msg, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build: %v\n%s", err, msg)
		}
		program, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		for data, mark := range marks {
			if got := strings.Contains(string(program), mark); got != (data == has) {
				t.Errorf("a program that calls %s has the data of %s: %v", call, data, got)
			}
		}
	}
}

func BenchmarkPropertiesFile(b *testing.B) {
	for b.Loop() {
		readSchemas(propertiesFile)
	}
}

// The prefix of a MessageId names the version that the data is of.
func TestBaseRegistry(t *testing.T) {
	data, err := os.ReadFile("messages.txt")
	first, _, _ := strings.Cut(string(data), "\n")
	_, version, ok := strings.Cut(first, "message registry Base ")
	if err != nil || !ok || !strings.HasPrefix(strings.TrimSpace(version), strings.TrimPrefix(BaseRegistry, "Base.")+".") {
		t.Fatalf("%v: %q is not of %s", err, first, BaseRegistry)
	}
}

func TestArgs(t *testing.T) {
	for id, want := range map[string]int{"Success": 0, "PropertyMissing": 1, "PropertyValueNotInList": 2} {
		if m, _ := BaseMessage(id); m.Args() != want {
			t.Errorf("%s takes %d arguments, want %d", id, m.Args(), want)
		}
	}
}

// The bytes are pinned, as services compare and replay them.
func TestErrorBody(t *testing.T) {
	m := Message{Severity: "Critical", Text: "No %1.", Resolution: "Ask."}
	for _, c := range []struct {
		args      []string
		text, say string
	}{{[]string{"fan"}, "No fan.", `["fan"]`}, {nil, "No %1.", `[]`}} {
		want := `{"error":{"@Message.ExtendedInfo":[{"@odata.type":"#Message.v1_3_1.Message","Message":"` + c.text +
			`","MessageArgs":` + c.say + `,"MessageId":"M.1.Fan","MessageSeverity":"Critical","Resolution":"Ask."}],` +
			`"code":"C.1.Fan","message":"` + c.text + `"}}`
		if got := string(m.ErrorBody("C.1.Fan", "M.1.Fan", c.args)); got != want {
			t.Errorf("ErrorBody(%q) = %s, want %s", c.args, got, want)
		}
	}
}
