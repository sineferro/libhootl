// SPDX-License-Identifier: BSD-3-Clause

package operator

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sineferro/libhootl/clock/duration"
)

const refs = "#/components/schemas/"

// registry makes the collection of schemas of an API or of a file.
func registry(at string, names map[reflect.Type]string) huma.Registry {
	r := huma.NewMapRegistry(at, func(t reflect.Type, _ string) string {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if name := names[t]; name != "" || t.Name() == "" {
			return name
		}
		return string(unicode.ToUpper(rune(t.Name()[0]))) + t.Name()[1:]
	})
	r.RegisterTypeAlias(reflect.TypeFor[duration.Duration](), reflect.TypeFor[length]())
	return r
}

// length is how a document describes a duration.Duration, whose package does not know huma.
type length struct{}

func (length) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeString, Pattern: duration.Pattern, Examples: []any{"30s"},
		PatternDescription: "a length of time, such as 30s"}
}

// Schema returns the JSON Schema of a type that is not part of an API, such as the type of a file. It uses only the Names, Words
// and Mend of c. The schema allows no members that it does not name.
func Schema(c Config, t reflect.Type) map[string]any {
	r := registry("#/$defs/", c.Names)
	s := r.Schema(t, true, "")
	c.tidy(r, false)
	plain(s)
	whole := asJSON(s).(map[string]any)
	whole["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	whole["$defs"] = asJSON(r.Map())
	return whole
}

// OneOf changes the schema of a body or a file: exactly one of the members has to be there. A body without exactly one is
// refused.
func OneOf(s *huma.Schema, members ...string) {
	for _, name := range members {
		s.OneOf = append(s.OneOf, &huma.Schema{Required: []string{name}})
	}
}

// enum lets a schema allow only these texts.
func enum[T ~string](s *huma.Schema, words []T) {
	s.Enum = make([]any, len(words))
	for i, word := range words {
		s.Enum[i] = string(word)
	}
}

// complete describes the refusals of a call, once huma has the call.
func (a *API) complete(c Call, size int64) {
	op := a.operation(c)
	delete(op.Responses, "default")
	for status, text := range map[string]string{"200": "It is done.", "204": "It is done. There is no body."} {
		if r := op.Responses[status]; r != nil && slices.Contains([]string{"", "OK", "No Content"}, r.Description) {
			r.Description = text
		}
	}
	in := 0
	for _, p := range op.Parameters {
		if !slices.ContainsFunc(c.Refuses, func(r Reason) bool { return r.Word == BadBody }) {
			panic("operator: " + c.ID + " has parameters, and does not say that it refuses one that is wrong")
		}
		if p.In == "path" {
			in++
		}
	}
	if in != strings.Count(c.Path, "{") {
		panic("operator: " + c.ID + " does not say what each name in its path is") // huma sees none inside another type
	}
	refuses := slices.Clone(c.Refuses)
	op.Extensions = map[string]any{}
	if a.config.ReadOnly != "" {
		op.Extensions[forReaders] = c.Readers
	}
	if op.RequestBody != nil {
		if c.Example == "" {
			panic("operator: " + c.ID + " has a body, and no example of one")
		}
		body := op.RequestBody.Content[jsonType]
		body.Example = jsontext.Value(c.Example)
		op.Extensions["x-max-body-bytes"] = size
		refuses = append(refuses, Reason{http.StatusRequestEntityTooLarge, TooLarge,
			"The body has more than " + strconv.FormatInt(size, 10) + " bytes."},
			Reason{http.StatusRequestTimeout, TooLate,
				"The body did not come within " + strconv.Itoa(int(bodyIn/time.Second)) + " seconds."})
	}
	if a.follows[c.ID] {
		refuses = append(refuses, Reason{http.StatusServiceUnavailable, Busy,
			"Too many clients wait already. Try again in a while."})
	}
	if a.config.Token != "" {
		op.Responses["401"] = &huma.Response{Description: "The token is not the API's. There is no body.",
			Headers: map[string]*huma.Param{"WWW-Authenticate": {Schema: &huma.Schema{Const: "Bearer"}}}}
	}
	refusal := a.huma.OpenAPI().Components.Schemas.Schema(reflect.TypeOf(a.config.Refusal), true, "").Ref
	answer := func(text string, only *huma.Schema) *huma.Response {
		s := &huma.Schema{Ref: refusal}
		if only != nil {
			s.Properties = map[string]*huma.Schema{"reason": only}
		}
		return &huma.Response{Description: text, Content: map[string]*huma.MediaType{jsonType: {Schema: s}}}
	}
	slices.SortStableFunc(refuses, func(a, b Reason) int { return strings.Compare(a.Word, b.Word) })
	by := map[int][]Reason{}
	for _, r := range refuses {
		by[r.Status] = append(by[r.Status], r)
	}
	for status, all := range by {
		text, words := http.StatusText(status)+", with one of these reasons:\n", []string{}
		for _, r := range all {
			text += "\n- `" + r.Word + "`: " + r.Text
			words = append(words, r.Word)
		}
		only := new(huma.Schema)
		if enum(only, words); c.Else != "" {
			only = nil
		}
		op.Responses[strconv.Itoa(status)] = answer(text, only)
	}
	if c.Else != "" {
		op.Responses["default"] = answer(c.Else, nil)
	}
}

func (a *API) operation(c Call) *huma.Operation {
	at := a.huma.OpenAPI().Paths[c.Path]
	for _, op := range []*huma.Operation{at.Get, at.Put, at.Post, at.Delete} {
		if op != nil && op.OperationID == c.ID {
			return op
		}
	}
	panic("operator: " + c.ID + " is of the method " + c.Method)
}

// describe makes the document. It runs after every call was added.
func (a *API) describe() {
	all := a.huma.OpenAPI().Components.Schemas
	for _, name := range []string{"reason", "detail"} {
		if s := all.Schema(reflect.TypeOf(a.config.Refusal), false, ""); s.Properties[name] == nil {
			panic("operator: the refusal of the API has no member " + name)
		}
	}
	a.config.tidy(all, true)
	a.schedulable(all)
	for _, c := range a.config.Calls {
		op := a.operation(c)
		for _, p := range op.Parameters {
			plain(p.Schema)
			p.Description, p.Schema.Description = p.Schema.Description, ""
			p.Explode = nil // which is about lists alone
		}
		for _, r := range op.Responses {
			if body := r.Content[jsonType]; body != nil {
				plain(body.Schema)
			}
		}
		if op.RequestBody != nil {
			all.SchemaFromRef(op.RequestBody.Content[jsonType].Schema.Ref).AdditionalProperties = false
		}
	}
	a.document = asJSON(a.huma.OpenAPI())
}

// tidy removes from the schemas what is not about the JSON. If a schema is open, a reader has to ignore members it does not know.
func (c Config) tidy(all huma.Registry, open bool) {
	for name, change := range c.Mend {
		s := all.Map()[name]
		if s == nil {
			panic("operator: there is no schema " + name)
		}
		change(s)
	}
	for at, words := range c.Words {
		of, name, _ := strings.Cut(at, ".")
		s := all.Map()[of]
		if s != nil {
			s = s.Properties[name]
		}
		if s == nil {
			panic("operator: there is no member " + at)
		}
		for s.Items != nil {
			s = s.Items
		}
		if each, is := s.AdditionalProperties.(*huma.Schema); is {
			s = each
		}
		enum(s, words)
	}
	for _, s := range all.Map() {
		if plain(s); open {
			s.AdditionalProperties = nil
		}
		s.PrecomputeMessages() // which huma did before the changes
	}
}

// quoted finds a word in single quotes. The tags of Go cannot have the backquotes of Markdown.
var quoted = regexp.MustCompile(`\B'([^' ]+)'\B`)

// plain removes what huma adds and a client does not need: how many bits Go has for a number, and that null means the same as a
// member that is left out.
func plain(s *huma.Schema) {
	if s == nil {
		return
	}
	if s.Nullable = false; s.Type == huma.TypeInteger || s.Type == huma.TypeNumber {
		s.Format = ""
	}
	s.Description = quoted.ReplaceAllString(s.Description, "`$1`")
	for _, p := range s.Properties {
		plain(p)
	}
	plain(s.Items)
	if each, is := s.AdditionalProperties.(*huma.Schema); is {
		plain(each)
		each.PrecomputeMessages() // which huma forgets
	}
}

func asJSON(v any) (plain any) {
	b, err := json.Marshal(v)
	if err == nil {
		err = json.Unmarshal(b, &plain)
	}
	if err != nil {
		panic(err)
	}
	return plain
}
