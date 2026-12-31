// SPDX-License-Identifier: BSD-3-Clause

// Package yamlfile reads the YAML files that people write for a program into a struct, and explains in plain words what is wrong
// with a file: the line, the place, what is there and what was expected.
//
// It refuses YAML that means something else than it seems to say, or that a reader may drop without a word:
//
//   - a number that is not written in decimal digits, or as 0x and hexadecimal digits, where a number is read: YAML reads 010 as
//     8. A fraction may have a point and an exponent
//   - a fraction where a whole number is read, even 1.0
//   - true and false without quotes where a text is read
//   - an empty item of a list and an empty value of a map: a list would lose the item
//   - anchors, aliases, merge keys, and tags of a program's own
//   - an unknown key, and a key that is there twice
//   - a list that is longer or shorter than the array it is read into
//
// A file may say what it is with the keys apiVersion and kind, as those of Kubernetes do. Give what they must be as a Head. A
// file of another version or kind is then refused for that, and not for a key that it alone has. For a file without the two keys,
// give an empty Head.
//
// An error quotes what is in the file. So do not use this package for a file that holds a password.
package yamlfile

import (
	"bytes"
	"cmp"
	"encoding"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/sineferro/libhootl/files/bounded"
)

// ErrKind means that the file is of another kind than the caller asked for. errors.Is finds it in the error of Read, as it
// finds bounded.ErrTooLong for a file over the limit.
var ErrKind = errors.New("has the wrong kind")

// The other things that can be wrong. The path of the file goes before these words.
var (
	errTooLong   = fmt.Errorf("is %w", bounded.ErrTooLong)
	errSyntax    = errors.New("is not YAML")
	errEmpty     = errors.New("holds no document")
	errDocuments = errors.New("holds more than one document")
	errVersion   = errors.New("has an unknown version")
	errForm      = errors.New("uses a feature of YAML that is not allowed here")
	errUnknown   = errors.New("has an unknown field")
	errTwice     = errors.New("has a duplicate key")
	errType      = errors.New("has a value of the wrong type")
)

// fault is what is wrong with a file, and where.
type fault struct {
	kind error  // one of those above
	form error  // the error of the caller, for errors.Is. It is not in the text
	line int    // 0 if there is none
	at   string // the place, such as /hosts/a, or ""
	why  string
}

func (e *fault) Error() string {
	says := e.kind.Error()
	if e.line > 0 {
		says += ": line " + strconv.Itoa(e.line)
	}
	for _, more := range []string{e.at, e.why} {
		if more != "" {
			says += ": " + more
		}
	}
	return says
}

func (e *fault) Unwrap() []error {
	if e.form == nil {
		return []error{e.kind}
	}
	return []error{e.kind, e.form}
}

// At puts the path of the file before an error of Read, so that the two read as a sentence. Any other error gets a colon after
// the path.
func At(path string, err error) error {
	if _, is := err.(*fault); is {
		return fmt.Errorf("%s %w", path, err)
	}
	return fmt.Errorf("%s: %w", path, err)
}

// Head has the values that the keys apiVersion and kind of a file must have. One that is empty is not checked. A key that the
// file has must still be a field of the struct.
type Head struct{ Version, Kind string }

// Read reads one YAML document of at most most bytes from r into v, a pointer to a struct. A field that the file does not name
// keeps its value. Read checks the head first, because a file of another version may have other keys.
//
// If the file is wrong, errors.Is finds form in the error. form may be nil. An error of r itself is returned as it is.
func (d Decoder) Read(r io.Reader, most int, head Head, form error, v any) error {
	text, err := bounded.Read(r, int64(most))
	var e *fault
	switch {
	case errors.Is(err, bounded.ErrTooLong):
		e = &fault{kind: errTooLong, why: fmt.Sprintf("the limit is %d bytes", most)}
	case err != nil:
		return err
	default:
		e = d.read(text, head, v)
	}
	if e == nil {
		return nil
	}
	e.form = form
	return e
}

// ReadFile reads the file at path as Read does. Every error names the path. The file must be a regular one: a pipe is refused,
// with an error that wraps bounded.ErrNotRegular.
func (d Decoder) ReadFile(path string, most int, head Head, form error, v any) error {
	f, err := bounded.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := d.Read(f, most, head, form, v); err != nil {
		return At(path, err)
	}
	return nil
}

func (by Decoder) read(text []byte, head Head, v any) *fault {
	var doc yaml.Node
	d := yaml.NewDecoder(bytes.NewReader(text))
	if err := d.Decode(&doc); err == io.EOF {
		return &fault{kind: errEmpty}
	} else if err != nil {
		return said(errSyntax, 0, err)
	}
	if d.Decode(new(yaml.Node)) != io.EOF {
		return &fault{kind: errDocuments}
	}
	root := doc.Content[0]
	if e := head.check(root); e != nil {
		return e
	}
	if e := plain(root, ""); e != nil {
		return e
	}
	w := walk{by: by}
	if e := w.keys(reflect.TypeOf(v).Elem(), root, ""); e != nil {
		return e
	}
	err := by.decode(text, root, v)
	if err == nil {
		return nil
	}
	w.values = true
	if e := w.keys(reflect.TypeOf(v).Elem(), root, ""); e != nil {
		return e
	}
	if _, is := errors.AsType[*yaml.TypeError](err); is {
		return &fault{kind: errType}
	}
	return said(errType, 0, err)
}

// plain refuses the features of YAML that this package does not allow, and a key that is there twice, everywhere below n. It also
// makes the tree finite for all that comes after, as an alias can lead back to a node above it.
func plain(n *yaml.Node, at string) *fault {
	why := ""
	switch tag := n.ShortTag(); {
	case n.Anchor != "": // which stands before all of its aliases
		why = "an anchor, &" + n.Anchor + ": write the value out in each place"
	case tag == "!!merge":
		why = "a merge key, <<: write the keys themselves"
	case !slices.Contains(core, tag):
		why = "the tag " + tag + ": leave it out"
	}
	if why != "" {
		return &fault{kind: errForm, line: n.Line, at: at, why: why}
	}
	if n.Kind != yaml.MappingNode {
		for i, item := range n.Content {
			if e := plain(item, at+"/"+strconv.Itoa(i)); e != nil {
				return e
			}
		}
		return nil
	}
	type name struct {
		kind  yaml.Kind
		value string
	}
	first := map[name]int{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key := n.Content[i]
		place, is := below(at, key), name{key.Kind, key.Value}
		if e := plain(key, place); e != nil {
			return e
		}
		if before, twice := first[is]; twice {
			return &fault{kind: errTwice, line: key.Line, at: place, why: fmt.Sprintf("it is on line %d too", before)}
		}
		first[is] = key.Line
		if e := plain(n.Content[i+1], place); e != nil {
			return e
		}
	}
	return nil
}

// core are the tags that YAML gives to a value by itself.
var core = []string{"", "!!null", "!!bool", "!!int", "!!float", "!!str", "!!timestamp", "!!seq", "!!map"}

// below is the place of the value of key. It is one line, whatever the key has in it.
func below(at string, key *yaml.Node) string {
	name := key.Value
	if strings.ContainsFunc(name, func(r rune) bool { return !strconv.IsPrint(r) }) {
		name = strconv.Quote(name)
	}
	return at + "/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(name)
}

// check looks only at the head.
func (h Head) check(root *yaml.Node) *fault {
	if root.Kind != yaml.MappingNode && !null(root) {
		return &fault{kind: errType, line: root.Line, why: found(root) + ", expected a mapping of keys to values"}
	}
	for _, c := range []struct {
		key, want string
		kind      error
	}{{"apiVersion", h.Version, errVersion}, {"kind", h.Kind, ErrKind}} {
		if c.want == "" {
			continue
		}
		e := &fault{kind: c.kind, at: "/" + c.key, why: "missing, expected " + c.want}
		for i := 0; i+1 < len(root.Content); i += 2 {
			if key, value := root.Content[i], root.Content[i+1]; key.Value == c.key && !null(value) {
				if value.Kind == yaml.ScalarNode && value.Value == c.want {
					e = nil
					break
				}
				is := found(value)
				if value.Kind == yaml.ScalarNode {
					is = fmt.Sprintf("%.60q", value.Value)
				}
				e.line, e.why = value.Line, is+", expected "+c.want
			}
		}
		if e != nil {
			return e
		}
	}
	if null(root) {
		return &fault{kind: errEmpty}
	}
	return nil
}

var line = regexp.MustCompile(`^(?:yaml: )?(?:line (\d+): )?`)

// said keeps the words of the parser, or of a type that reads itself. The line is the one that they name, or else at.
func said(kind error, at int, err error) *fault {
	words := err.Error()
	is := line.FindStringSubmatch(words)
	if n, err := strconv.Atoi(is[1]); err == nil {
		at = n
	}
	return &fault{kind: kind, line: at, why: words[len(is[0]):]}
}

// walk looks for the first place in a document that its type cannot be read from.
type walk struct {
	by     Decoder
	values bool // whether to try the single values too. Only a file that the decoder refused needs that
}

func (w *walk) keys(t reflect.Type, n *yaml.Node, at string) *fault {
	t = pointed(t)
	of := t.Kind()
	switch {
	case w.takesAll(t):
		return nil
	case misread(t, n):
		return &fault{kind: errType, line: n.Line, at: at,
			why: fmt.Sprintf("%.60s, expected decimal digits with no 0 before them, or 0x and hexadecimal digits", n.Value)}
	case readsItself(t):
	case w.unquoted(t, n):
		return &fault{kind: errType, line: n.Line, at: at, why: fmt.Sprintf("%.60s must be in quotes to be text", n.Value)}
	case cut(t, n):
		return wrong(t, n, at)
	case n.Kind == yaml.MappingNode && (of == reflect.Struct || of == reflect.Map):
		return w.mapping(t, n, at)
	case n.Kind == yaml.SequenceNode && (of == reflect.Slice || of == reflect.Array):
		if of == reflect.Array && len(n.Content) != t.Len() {
			return &fault{kind: errType, line: n.Line, at: at,
				why: fmt.Sprintf("a list of %d, expected a list of %d", len(n.Content), t.Len())}
		}
		for i, item := range n.Content {
			place := at + "/" + strconv.Itoa(i)
			if null(item) && !w.takesNull(t.Elem()) {
				return empty(item, place)
			}
			if e := w.keys(t.Elem(), item, place); e != nil {
				return e
			}
		}
		return nil
	}
	if w.values {
		return try(t, n, at)
	}
	return nil
}

func (w *walk) mapping(t reflect.Type, n *yaml.Node, at string) *fault {
	var fields map[string]reflect.Type
	var others reflect.Type // what a key that is no field is read into, nil if it is refused
	switch {
	case t.Kind() == reflect.Map:
		others = t.Elem()
	case w.by.Tag == "json":
		fields = fieldsOfJSON(t)
	default:
		fields, others = fieldsOf(t)
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		place := below(at, key)
		of, known := fields[key.Value]
		if fields == nil {
			if misread(t.Key(), key) {
				return w.keys(t.Key(), key, place)
			}
			if w.values {
				if e := try(t.Key(), key, place); e != nil {
					return e
				}
			}
		}
		if !known && others != nil {
			of, known = others, true
			if null(value) && !w.takesNull(of) && !readsItself(pointed(of)) {
				return empty(value, place)
			}
		}
		if !known {
			return &fault{kind: errUnknown, line: key.Line, at: place,
				why: "the valid keys are " + strings.Join(slices.Sorted(maps.Keys(fields)), ", ")}
		}
		if e := w.keys(of, value, place); e != nil {
			return e
		}
	}
	return nil
}

// fieldsOf returns the types of the fields of a struct by their keys, as the decoder of YAML names them, with the fields of an
// inline struct among them. If an inline map takes all other keys, others is the type of its values.
func fieldsOf(t reflect.Type) (fields map[string]reflect.Type, others reflect.Type) {
	fields = map[string]reflect.Type{}
	for f := range t.Fields() {
		key, options, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		switch {
		case key == "-" || !f.IsExported() && !f.Anonymous:
		case slices.Contains(strings.Split(options, ","), "inline"):
			if f.Type.Kind() == reflect.Map {
				others = f.Type.Elem()
				continue
			}
			inner, _ := fieldsOf(pointed(f.Type)) // the decoder leaves out a map in there
			maps.Copy(fields, inner)
		case key == "":
			fields[strings.ToLower(f.Name)] = f.Type
		default:
			fields[key] = f.Type
		}
	}
	return fields, others
}

// fieldsOfJSON returns the types of the fields of a struct by the names that encoding/json gives them. If fields of several
// embedded structs have one name, the least deep of them has it. Among those, it is one that has the name by its tag. If that
// leaves several, none has it.
func fieldsOfJSON(t reflect.Type) map[string]reflect.Type {
	type found struct {
		of     reflect.Type
		tagged bool
		times  int
	}
	fields, seen := map[string]reflect.Type{}, map[reflect.Type]bool{t: true}
	hidden := map[string]bool{}
	for level := []reflect.Type{t}; len(level) > 0; {
		here, next := map[string]found{}, []reflect.Type{}
		for _, t := range level {
			for f := range t.Fields() {
				tag := f.Tag.Get("json")
				name, _, _ := strings.Cut(tag, ",")
				of, tagged := f.Type, name != ""
				if f.Anonymous && of.Kind() == reflect.Pointer {
					of = of.Elem()
				}
				embeds := f.Anonymous && of.Kind() == reflect.Struct
				switch {
				case tag == "-" || !f.IsExported() && !embeds:
				case embeds && !tagged:
					next = append(next, of)
				default:
					name = cmp.Or(name, f.Name)
					switch was := here[name]; {
					case was.of == nil || tagged && !was.tagged:
						here[name] = found{f.Type, tagged, 1}
					case tagged == was.tagged:
						was.times++
						here[name] = was
					}
				}
			}
		}
		for name, f := range here {
			if !hidden[name] && f.times == 1 {
				fields[name] = f.of
			}
			hidden[name] = true
		}
		level = slices.DeleteFunc(next, func(t reflect.Type) bool { return seen[t] })
		for _, t := range level { // only now, as a type that is there twice hides its own fields
			seen[t] = true
		}
	}
	return fields
}

// itself are the interfaces of a type that reads its value by its own code.
var itself = []reflect.Type{reflect.TypeFor[yaml.Unmarshaler](), reflect.TypeFor[encoding.TextUnmarshaler]()}

func readsItself(t reflect.Type) bool {
	return slices.ContainsFunc(itself, reflect.PointerTo(t).Implements)
}

func pointed(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

// takesAll reports whether a t takes any value, so that nothing in it can be wrong here.
func (w *walk) takesAll(t reflect.Type) bool {
	return t == reflect.TypeFor[yaml.Node]() || t.Kind() == reflect.Interface || w.by.asItIs(t)
}

// takesNull reports whether an empty value loses nothing where a t is read. A struct without fields has nothing to say.
func (w *walk) takesNull(t reflect.Type) bool {
	t = pointed(t)
	return w.takesAll(t) || t.Kind() == reflect.Struct && t.NumField() == 0
}

func empty(n *yaml.Node, at string) *fault {
	return &fault{kind: errType, line: n.Line, at: at, why: "nothing: write a value, or leave the entry out"}
}

var (
	whole    = regexp.MustCompile(`^(0|[1-9][0-9]*|0x[0-9a-fA-F]+)$`)
	fraction = regexp.MustCompile(`^-?(0|[1-9][0-9]*)?(\.[0-9]*)?([eE][-+]?[0-9]+)?$`)
)

// misread reports whether n is a number in a form that people read as another one, where a t is a number, or a single value that
// reads itself. Such a type is given the text, and would have to know the forms of YAML. A type that reads a text or a
// fraction is left alone.
func misread(t reflect.Type, n *yaml.Node) bool {
	is, tag, digits := t.Kind(), n.ShortTag(), n.Value
	integer := is >= reflect.Int && is <= reflect.Uint64
	switch {
	case n.Kind != yaml.ScalarNode || tag != "!!int" && tag != "!!float":
		return false
	case reflect.PointerTo(t).Implements(itself[1]) || t == reflect.TypeFor[time.Duration]():
		return false
	case readsItself(t):
		if !integer && is != reflect.String && is != reflect.Bool {
			return false
		}
	case is == reflect.Float32 || is == reflect.Float64:
		if tag != "!!int" {
			return !fraction.MatchString(digits)
		}
		integer = true
	case !integer || cut(t, n) && strings.ContainsAny(digits, ".eE"): // a fraction has better words
		return false
	}
	if integer {
		digits = strings.TrimPrefix(digits, "-")
	}
	return !whole.MatchString(digits)
}

// tagged has the words for what is there, by its tag. exact and kinds have those for what was expected, by the type of the field.
var (
	tagged = map[string]string{"!!map": "a mapping", "!!seq": "a list", "!!null": "nothing", "!!bool": "true or false",
		"!!int": "a number", "!!float": "a number"}
	exact = map[reflect.Type]string{reflect.TypeFor[time.Duration](): "a length of time such as 5m",
		reflect.TypeFor[time.Time](): "a time such as 2026-01-31T12:00:00Z"}
	kinds = map[reflect.Kind]string{reflect.String: "text", reflect.Bool: "true or false", reflect.Float64: "a number",
		reflect.Float32: "a number", reflect.Slice: "a list", reflect.Array: "a list",
		reflect.Map: "a mapping of keys to values", reflect.Struct: "a mapping of keys to values"}
)

func found(n *yaml.Node) string { return cmp.Or(tagged[n.ShortTag()], "text") }

// unquoted reports whether a text is expected and something without quotes is there that is no text, such as false.
func (w *walk) unquoted(t reflect.Type, n *yaml.Node) bool {
	return t.Kind() == reflect.String && n.Kind == yaml.ScalarNode && (n.ShortTag() == "!!bool" || w.by.rewrites(n))
}

// cut reports whether a whole number is expected and a fraction is there, which the decoder would cut.
func cut(t reflect.Type, n *yaml.Node) bool {
	return t.Kind() >= reflect.Int && t.Kind() <= reflect.Uint64 && n.ShortTag() == "!!float"
}

// try decodes one value. It does not return the words of the decoder, because they name types of Go.
func try(t reflect.Type, n *yaml.Node, at string) *fault {
	err := n.Decode(reflect.New(t).Interface())
	if err == nil {
		return nil
	}
	if _, decoders := errors.AsType[*yaml.TypeError](err); !decoders && exact[t] == "" {
		e := said(errType, n.Line, err)
		e.at = at
		return e
	}
	return wrong(t, n, at)
}

func wrong(t reflect.Type, n *yaml.Node, at string) *fault {
	want := cmp.Or(exact[t], kinds[t.Kind()], "a whole number that is not too large")
	return &fault{kind: errType, line: n.Line, at: at, why: found(n) + ", expected " + want}
}

func null(n *yaml.Node) bool { return n.ShortTag() == "!!null" }
