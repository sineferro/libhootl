// SPDX-License-Identifier: BSD-3-Clause

package operator

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sineferro/libhootl/clock/duration"
)

// taking is a call with the type of its body.
type taking struct {
	call string
	body reflect.Type
}

// form has the rules for a body.
type form struct {
	schema *huma.Schema // without its OneOf, which is in oneOf
	oneOf  []*huma.Schema
}

// hold prepares the check of each body by the schema that the document has, and checks the examples.
func (a *API) hold() {
	all := a.huma.OpenAPI().Components.Schemas
	for _, t := range a.taking {
		s := *all.SchemaFromRef(all.Schema(t.body, true, "").Ref)
		f := &form{&s, s.OneOf}
		// Huma looks for required members only in a schema that names its type, which those in OneOf do not. AnyOf is only in the
		// body of a schedule, which finds the act itself.
		s.OneOf, s.AnyOf, s.AdditionalProperties = nil, nil, nil
		a.bodies[reflect.PointerTo(t.body)] = f
	}
	for _, t := range a.taking {
		if err := a.read([]byte(a.calls[t.call].Example), reflect.New(t.body).Interface()); err != nil {
			panic("operator: the example of " + t.call + " is no body of it: " + err.Error())
		}
	}
}

const (
	otherValue = "expected another value"
	maxTold    = 5
)

// read reads a body and checks it. A member that is null counts as left out. The error is for the client: it has the names and
// the limits of the document, and nothing that the client has sent.
func (a *API) read(b []byte, v any) error {
	var members map[string]jsontext.Value
	if err := json.Unmarshal(b, &members); err != nil || members == nil {
		return errors.New("expected one JSON object that has no member twice")
	}
	maps.DeleteFunc(members, func(_ string, v jsontext.Value) bool { return v.Kind() == jsontext.KindNull })
	f := a.bodies[reflect.TypeOf(v)]
	var wrong []string
	for name := range members {
		if f.schema.Properties[name] == nil {
			wrong = append(wrong, "there is a member that this call does not have")
			break
		}
	}
	if says := f.excludes(members); says != "" {
		wrong = append(wrong, says)
	}
	b, err := json.Marshal(members)
	if err != nil {
		return errors.New(otherValue)
	}
	var plain any
	if err := json.Unmarshal(b, &plain); err != nil { // only a number can be wrong by now
		return errors.New("there is a number that is too large")
	}
	var found huma.ValidateResult
	all := a.huma.OpenAPI().Components.Schemas
	huma.Validate(all, f.schema, huma.NewPathBuffer(nil, 0), huma.ModeWriteToServer, plain, &found)
	for _, err := range found.Errors {
		if e, is := errors.AsType[*huma.ErrorDetail](err); is {
			wrong = append(wrong, named(a.place(f.schema, e.Location), e.Message))
		}
	}
	if len(wrong) > maxTold {
		wrong = append(wrong[:maxTold], "and more")
	}
	if len(wrong) > 0 {
		return errors.New(strings.Join(wrong, "; "))
	}
	if err := json.Unmarshal(b, v, json.RejectUnknownMembers(true)); err != nil {
		at, says := "", otherValue
		if e, is := errors.AsType[*json.SemanticError](err); is {
			switch {
			case e.GoType == reflect.TypeFor[duration.Duration]():
				says = "expected a length of time of at most 2562047h"
			case errors.Is(err, strconv.ErrRange):
				says = "expected a smaller number"
			case errors.Is(err, strconv.ErrSyntax):
				says = "expected an integer in digits alone"
			case errors.Is(err, json.ErrUnknownName):
				says = "expected only members that it has"
			}
			for name := range e.JSONPointer.Tokens() {
				if f.schema.Properties[name] != nil {
					at = name
				}
				break
			}
		}
		return errors.New(named(at, says))
	}
	return nil
}

// excludes says what is wrong if a body does not have exactly one of the members that exclude each other. It returns "" if
// nothing is wrong.
func (f *form) excludes(members map[string]jsontext.Value) string {
	some, names := 0, []string{}
	for _, one := range f.oneOf {
		names = append(names, strings.Join(one.Required, " with "))
		if !slices.ContainsFunc(one.Required, func(name string) bool { return members[name] == nil }) {
			some++
		}
	}
	if len(f.oneOf) == 0 || some == 1 {
		return ""
	}
	return "expected exactly one of " + strings.Join(names, ", ")
}

// named turns a message of huma about a value into a detail, with the name of the value. The detail must not quote the client.
// Huma quotes it only behind a colon, or in messages that begin in other ways than those that are kept here.
func named(name, message string) string {
	says, _, _ := strings.Cut(message, ": ")
	switch {
	case message == "invalid integer", message == "invalid float", message == "invalid boolean":
		says = "expected " + strings.TrimPrefix(message, "invalid ")
	case strings.HasPrefix(message, "required "):
		says = "expected a value"
	case !strings.HasPrefix(message, "expected "):
		says = otherValue
	}
	if name == "" {
		return says
	}
	return name + ": " + says
}

// place returns the part of a place in a body that the schema has names for. The rest may be a key that the client chose.
func (a *API) place(s *huma.Schema, at string) (known string) {
	for {
		for s != nil && s.Ref != "" {
			s = a.huma.OpenAPI().Components.Schemas.SchemaFromRef(s.Ref)
		}
		if s == nil || at == "" {
			return known
		}
		if index, rest, is := strings.Cut(at, "]"); is && index[0] == '[' && s.Items != nil {
			known, at, s = known+index+"]", rest, s.Items
			continue
		}
		at = strings.TrimPrefix(at, ".")
		next := ""
		for name := range s.Properties {
			rest, is := strings.CutPrefix(at, name)
			if is && len(name) > len(next) && (rest == "" || rest[0] == '.' || rest[0] == '[') {
				next = name
			}
		}
		if next == "" {
			return known
		}
		if known != "" {
			known += "."
		}
		known, at, s = known+next, at[len(next):], s.Properties[next]
	}
}

// refusalOf turns an error of huma into a refusal. parameters are those of the call.
func refusalOf(e *huma.ErrorModel, parameters []*huma.Param) Refusal {
	switch e.Status {
	case http.StatusRequestEntityTooLarge:
		return Refusal{Status: e.Status, Reason: TooLarge}
	case http.StatusRequestTimeout:
		return Refusal{Status: e.Status, Reason: TooLate}
	}
	no := Refusal{Status: http.StatusBadRequest, Reason: BadBody}
	var all []string
	for _, d := range e.Errors {
		where, name, _ := strings.Cut(d.Location, ".")
		switch {
		case name == "" && (where == "body" || where == "query"): // of read and of ask
			all = append(all, d.Message)
		case where == "query" || where == "path":
			says := d.Message
			for _, p := range parameters { // huma reads some types itself, and then quotes the value
				if p.Name == name && p.Schema.PatternDescription != "" {
					says = "expected string to be " + p.Schema.PatternDescription
				}
			}
			all = append(all, named(name, says))
		}
	}
	switch {
	case len(e.Errors) == 0:
		no.Detail = "the body is missing"
	case all == nil:
		no.Detail = "the body cannot be read"
	default:
		no.Detail = strings.Join(all, "; ")
	}
	return no
}
