// SPDX-License-Identifier: BSD-3-Clause

// Package dmtf answers questions about Redfish from what DMTF publishes: whether a name is one of its schemas, whether a client
// may change a property, and what a standard message says. It has the data of release 2026.2 in it and needs no files or network.
//
// It knows all schemas and all their versions, but not what a vendor adds under Oem, and not whether a service implements them.
//
// The data is large, so it is in a program only if the program needs it: each function brings its own, and importing the package
// brings none. It is read when a function is called for the first time, which takes a few milliseconds.
//
// The data belongs to DMTF, under the BSD licence in LICENSE-DMTF.md.
package dmtf

import (
	_ "embed"
	"encoding/json"
	"iter"
	"maps"
	"strconv"
	"strings"
	"sync"
)

// The files are read through a sync.Once in a function. A sync.OnceValue in a variable would be set when a program starts, and
// the linker would then keep the file in every program that imports the package.
var (
	//go:embed names.txt
	namesFile string
	names     struct {
		once              sync.Once
		properties, words Names
	}

	//go:embed properties.txt
	propertiesFile string
	properties     struct {
		once    sync.Once
		schemas map[string]*schema
	}

	//go:embed messages.txt
	messagesFile string
	messages     struct {
		once sync.Once
		byID map[string]Message
	}

	//go:embed events.txt
	eventsFile string
	events     struct {
		once   sync.Once
		byName map[string]Event
	}
)

// Names is a set of names. The zero value is empty.
type Names struct{ exact, folded map[string]struct{} }

// Has reports whether name is in the set.
func (n *Names) Has(name string) bool {
	_, ok := n.exact[name]
	return ok
}

// HasFold is Has, but ignores the case.
func (n *Names) HasFold(name string) bool {
	_, ok := n.folded[strings.ToLower(name)]
	return ok
}

// All returns the names, in no order.
func (n *Names) All() iter.Seq[string] { return maps.Keys(n.exact) }

func (n *Names) add(name string) {
	if n.exact == nil {
		n.exact, n.folded = map[string]struct{}{}, map[string]struct{}{}
	}
	n.exact[name], n.folded[strings.ToLower(name)] = struct{}{}, struct{}{}
}

// Properties returns the names of all properties in the schemas, such as SerialNumber and @odata.id.
func Properties() *Names {
	readNames()
	return &names.properties
}

// Words returns the names of all properties, and the values of all properties that have a fixed list of values, such as
// GracefulShutdown. It leaves out values with a blank in them. A text that is one of these words says nothing about a certain
// machine.
func Words() *Names {
	readNames()
	return &names.words
}

func readNames() {
	names.once.Do(func() {
		for line := range lines(namesFile) {
			name, value := strings.CutPrefix(line, "=")
			names.words.add(name)
			if !value {
				names.properties.add(name)
			}
		}
	})
}

// lines returns the lines of a data file without the comment at its top.
func lines(file string) func(func(string) bool) {
	for strings.HasPrefix(file, "# ") {
		_, file, _ = strings.Cut(file, "\n")
	}
	return strings.SplitSeq(strings.TrimSuffix(file, "\n"), "\n")
}

// version is the version of a schema: major, minor and errata.
type version [3]int

// schema has the versions of a schema. For each pointer, readOnly has the first and last versions that mark it, in pairs, and
// writable those of the versions that have it and do not mark it.
type schema struct {
	versions           map[version]bool
	readOnly, writable map[string][]version
}

// ReadOnly reports whether DMTF's schema marks a property as read-only, or an object that the property is in. odataType is the
// @odata.type of the resource, such as #ComputerSystem.v1_20_0.ComputerSystem, and pointer the JSON pointer to the property.
//
// known is false if DMTF does not say: there is no such schema, no such version of it, or no such property in that version. The
// same goes for a property under Oem, for one in an array that is not itself read-only, and for one in an object that SNIA's
// Swordfish defines. If readOnly is true, known is true.
//
// A service may still refuse to change a property that the schema does not mark, or take a change of one that it does.
//
// Many schemas share types, such as Location, and do not say which version of the type they mean. ReadOnly then takes the newest
// version, also for an old version of the schema. Where a service may put the whole resource in place of a link, ReadOnly knows
// only the link: its @odata.id.
func ReadOnly(odataType, pointer string) (readOnly, known bool) {
	name, rest, _ := strings.Cut(strings.TrimPrefix(odataType, "#"), ".v")
	number, _, typed := strings.Cut(rest, ".")
	v, ok := parseVersion(number, "_")
	if !typed || !ok {
		return false, false
	}
	properties.once.Do(func() { properties.schemas = readSchemas(propertiesFile) })
	s := properties.schemas[name]
	if s == nil || !s.versions[v] {
		return false, false
	}
	for p := pointer; strings.HasPrefix(p, "/"); p = p[:strings.LastIndexByte(p, '/')] {
		if within(v, s.readOnly[p]) {
			return true, true
		}
	}
	return false, within(v, s.writable[pointer])
}

// within reports whether v is in one of the ranges, each given by its first and last version.
func within(v version, ranges []version) bool {
	for ; len(ranges) > 0; ranges = ranges[2:] {
		if compare(ranges[0], v) <= 0 && compare(v, ranges[1]) <= 0 {
			return true
		}
	}
	return false
}

func readSchemas(file string) map[string]*schema {
	out := map[string]*schema{}
	var s *schema
	var newest version
	for line := range lines(file) {
		first, rest, _ := strings.Cut(line, " ")
		pointer, writable := strings.CutPrefix(first, "=")
		if pointer[0] != '/' {
			s = &schema{versions: map[version]bool{}, readOnly: map[string][]version{}, writable: map[string][]version{}}
			out[first] = s
			for r := range strings.SplitSeq(rest, " ") {
				from, to, several := strings.Cut(r, "-")
				newest, _ = parseVersion(from, ".")
				s.versions[newest] = true
				for last, _ := strconv.Atoi(to); several && newest[2] < last; {
					newest[2]++
					s.versions[newest] = true
				}
			}
			continue
		}
		into := s.readOnly
		if writable {
			into = s.writable
		}
		for r := range strings.SplitSeq(rest, " ") {
			from, to, _ := strings.Cut(r, "-")
			a, _ := parseVersion(from, ".")
			b, ended := parseVersion(to, ".")
			if !ended {
				b = newest
			}
			into[pointer] = append(into[pointer], a, b)
		}
	}
	return out
}

func parseVersion(s, between string) (v version, ok bool) {
	parts := strings.Split(s, between)
	if len(parts) != len(v) {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil {
			return v, false
		}
		v[i] = int(n)
	}
	return v, true
}

func compare(a, b version) int {
	for i := range a {
		if a[i] != b[i] {
			return a[i] - b[i]
		}
	}
	return 0
}

// Message is a message of a registry. In Text, %1 stands for the first argument, %2 for the second, and so on.
type Message struct{ Severity, Text, Resolution string }

// BaseRegistry begins the MessageId of a message of the Base registry that the data has: BaseRegistry + ".PropertyUnknown".
const BaseRegistry = "Base.1.24"

// BaseMessage returns a message of the Base registry, which has the messages that every service may use. id is the last part of a
// MessageId: PropertyUnknown for Base.1.24.PropertyUnknown. It returns false if there is no such message.
func BaseMessage(id string) (Message, bool) {
	messages.once.Do(func() {
		messages.byID = map[string]Message{}
		for id, m := range readMessages(messagesFile) {
			messages.byID[id] = m
		}
	})
	m, ok := messages.byID[id]
	return m, ok
}

func readMessages(file string) iter.Seq2[string, Message] {
	return func(yield func(string, Message) bool) {
		for line := range lines(file) {
			f := strings.Split(line, "\t")
			if !yield(f[0], Message{Severity: f[1], Text: f[2], Resolution: f[3]}) {
				return
			}
		}
	}
}

// Event is a message of a registry whose messages tell of something that happened, and not of a request. ID is its MessageId,
// such as SensorEvent.1.2.SensorRestored.
type Event struct {
	ID string
	Message
}

// SensorEvent returns a message of the SensorEvent registry, which has those of a sensor's reading and its thresholds. name is
// the last part of the MessageId. It returns false if there is no such message.
func SensorEvent(name string) (Event, bool) { return event("SensorEvent", name) }

// ResourceEvent is SensorEvent for the ResourceEvent registry, which has the messages of a resource that changed or failed.
func ResourceEvent(name string) (Event, bool) { return event("ResourceEvent", name) }

func event(registry, name string) (Event, bool) {
	events.once.Do(func() {
		events.byName = map[string]Event{}
		for id, m := range readMessages(eventsFile) {
			registry, _, _ := strings.Cut(id, ".")
			events.byName[registry+id[strings.LastIndexByte(id, '.'):]] = Event{id, m}
		}
	})
	e, ok := events.byName[registry+"."+name]
	return e, ok
}

// Fill returns the text with these arguments in it. An argument that itself has %1 in it stays as it is.
func (m Message) Fill(args ...string) string {
	pairs := make([]string, 0, 2*len(args))
	for i := len(args) - 1; i >= 0; i-- { // the last first, or %1 would match in %10
		pairs = append(pairs, "%"+strconv.Itoa(i+1), args[i])
	}
	return strings.NewReplacer(pairs...).Replace(m.Text)
}

// Args is how many arguments the text of the message has places for.
func (m Message) Args() int {
	n := 0
	for strings.Contains(m.Text, "%"+strconv.Itoa(n+1)) {
		n++
	}
	return n
}

// ErrorBody is the body of an error answer that tells of this message: DMTF's error object with the message in its
// @Message.ExtendedInfo. code is the code of the error and id the MessageId. It does not check the number of args.
func (m Message) ErrorBody(code, id string, args []string) []byte {
	type info struct {
		Type            string   `json:"@odata.type"`
		Message         string   `json:"Message"`
		MessageArgs     []string `json:"MessageArgs"`
		MessageID       string   `json:"MessageId"`
		MessageSeverity string   `json:"MessageSeverity"`
		Resolution      string   `json:"Resolution"`
	}
	var v struct {
		Error struct {
			Info    []info `json:"@Message.ExtendedInfo"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	text := m.Fill(args...)
	v.Error.Info = []info{{"#Message.v1_3_1.Message", text, append([]string{}, args...), id, m.Severity, m.Resolution}}
	v.Error.Code, v.Error.Message = code, text
	b, _ := json.Marshal(v) // strings and slices of strings only
	return b
}
