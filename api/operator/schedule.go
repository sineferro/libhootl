// SPDX-License-Identifier: BSD-3-Clause

package operator

import (
	"context"
	"encoding/json/jsontext"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sineferro/libhootl/clock/duration"
)

// The words of the refusals that Schedules makes, beside BadBody. The call that schedules has to list them in its Refuses, with
// all words that its acts are refused with.
const (
	Past  = "past"   // the instant is over
	NoAct = "no-act" // there is no act of that name
)

// Due tells a client that its act is scheduled.
type Due struct {
	ID  int       `json:"id" doc:"The number of the act. Take it back by that."`
	Due time.Time `json:"due" doc:"The instant at which it will be done."`
}

// act is a call that can be scheduled. Its name is the path of the call with dashes, without the {id} at the end.
type act struct {
	path  string
	name  string
	open  bool // the path ends in {id}
	body  reflect.Type
	later func(ctx context.Context, at time.Time, rest string, body []byte) (Due, error)
}

// Act makes a call that a client can do now, or schedule by the call of Schedules. now does it. later checks the input as far as
// it can, and schedules it.
//
// A client names an act by its path below the version, with dashes for slashes. So an act has these rules, and New panics where
// one is broken:
//
//   - The input I has a field Body.
//   - The path has no parameters, or one, which is {id} and ends the path. Then I has a string field ID with the tag path:"id".
//   - Without a parameter, Call.ID is the name of the act.
//   - No other call has a path that gives the same name, as /v0/a/b and /v0/a-b do.
//   - The name of an act with an {id} does not begin the name of another act. With acts at /v0/node/{id} and /v0/node/power/{id},
//     a client that schedules node-power-7 could mean either. Make one of them a call that cannot be scheduled, or rename it.
func Act[I, O any](now func(context.Context, *I) (O, error), later func(context.Context, time.Time, *I) (Due, error)) Doer {
	return func(a *API, op huma.Operation) {
		in := reflect.TypeFor[I]()
		body, hasBody := in.FieldByName("Body")
		id, hasID := in.FieldByName("ID")
		name, open := strings.CutSuffix(nameOf(op.Path), "{id}")
		wrong := ""
		switch {
		case !hasBody:
			wrong = "its input has no field Body"
		case strings.Contains(name, "{"):
			wrong = "its path may have no parameter but {id} at its end"
		case open && (!hasID || id.Type.Kind() != reflect.String || id.Tag.Get("path") != "id"):
			wrong = "its input has no string field ID with the tag path:\"id\""
		case !open && name != op.OperationID:
			wrong = "its ID is not its path with dashes, " + name
		}
		if wrong != "" {
			panic("operator: the act " + op.OperationID + " does not fit: " + wrong)
		}
		Gives(now)(a, op)
		a.acts = append(a.acts, act{op.Path, name, open, body.Type,
			func(ctx context.Context, at time.Time, rest string, b []byte) (Due, error) {
				in := new(I)
				v := reflect.ValueOf(in).Elem()
				if err := a.read(b, v.FieldByIndex(body.Index).Addr().Interface()); err != nil {
					return Due{}, Refusal{http.StatusBadRequest, BadBody, "in body: " + err.Error()}
				}
				if open {
					v.FieldByIndex(id.Index).SetString(rest)
				}
				return later(ctx, at, in)
			}})
	}
}

// nameOf turns a path into the name of an act: /v0/facts/feed is facts-feed.
func nameOf(path string) string {
	_, below, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	return strings.ReplaceAll(below, "/", "-")
}

// distinct panics if a client could mean two calls by the name of one act.
func (a *API) distinct() {
	for i, of := range a.acts {
		for _, other := range a.acts[i+1:] {
			// Huma refuses two calls of one ID, which two acts of one name without an {id} are.
			if of.open && strings.HasPrefix(other.name, of.name) || other.open && strings.HasPrefix(of.name, other.name) {
				panic("operator: a client that schedules an act by its name cannot tell " + of.path + " from " + other.path)
			}
		}
	}
	for _, c := range a.config.Calls {
		name := nameOf(c.Path)
		a.fixed[name] = true
		for _, of := range a.acts {
			if name == of.name && c.Path != of.path {
				panic("operator: a client that schedules an act by its name cannot tell " + of.path + " from " + c.Path)
			}
		}
	}
}

type addBody struct {
	Act   string             `json:"act" doc:"The name of the act, which is its path with dashes for slashes."`
	Body  jsontext.Value     `json:"body" doc:"The body of that call."`
	At    *string            `json:"at,omitempty" doc:"The instant to do it at." format:"date-time"`
	After *duration.Duration `json:"after,omitempty" doc:"How long from now to do it."`
}

func (addBody) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Properties["body"] = &huma.Schema{Type: huma.TypeObject, Description: s.Properties["body"].Description}
	OneOf(s, "at", "after")
	return s
}

func (b addBody) due(now time.Time) (at time.Time, err error) {
	switch {
	case b.At != nil:
		if at, err = time.Parse(time.RFC3339, *b.At); err != nil {
			return at, Refusal{Status: http.StatusBadRequest, Reason: BadBody}
		}
	default:
		at = now.Add(b.After.Duration)
	}
	if at = at.UTC(); at.Before(now) {
		return at, Refusal{Status: http.StatusBadRequest, Reason: Past}
	} else if at.Year() > 9999 { // RFC 3339 cannot write such a year
		return at, Refusal{http.StatusBadRequest, BadBody, "expected an instant before the year 10000"}
	}
	return at, nil
}

// Schedules makes the call by which a client schedules any Act of the API. now returns the present time, by which the client's
// "after" counts.
func Schedules(now func() time.Time) Doer {
	return func(a *API, op huma.Operation) {
		a.adds = reflect.TypeFor[addBody]()
		Gives(func(ctx context.Context, in *Body[addBody]) (Due, error) {
			at, err := in.Body.due(now())
			if err != nil {
				return Due{}, err
			}
			for _, of := range a.acts {
				rest, is := strings.CutPrefix(in.Body.Act, of.name)
				if of.open && a.fixed[in.Body.Act] { // it names a call that cannot wait, and no {id}
					continue
				}
				if is && of.open == (rest != "") {
					return of.later(ctx, at, rest, in.Body.Body)
				}
			}
			return Due{}, Refusal{Status: http.StatusBadRequest, Reason: NoAct}
		})(a, op)
	}
}

// schedulable puts each act and its body into the schema of the call that schedules them.
func (a *API) schedulable(all huma.Registry) {
	if a.adds == nil {
		return
	}
	s := all.SchemaFromRef(all.Schema(a.adds, true, "").Ref)
	for _, of := range a.acts {
		name := &huma.Schema{Const: of.name}
		if of.open {
			name = &huma.Schema{Type: huma.TypeString, Pattern: "^" + of.name + "."}
		}
		s.AnyOf = append(s.AnyOf, &huma.Schema{Type: huma.TypeObject,
			Properties: map[string]*huma.Schema{"act": name, "body": all.Schema(of.body, true, "")}})
	}
}

type clearBody struct {
	ID  *int  `json:"id,omitempty" doc:"The number that the act was given."`
	All *bool `json:"all,omitempty" doc:"Every act that waits."`
}

func (clearBody) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Properties["all"].Const = true
	OneOf(s, "id", "all")
	return s
}

// Clears makes the call by which a client takes back scheduled acts: one by its number, or all of them.
func Clears(one func(id int) error, all func()) Doer {
	return Does(func(_ context.Context, in *Body[clearBody]) error {
		if in.Body.ID != nil {
			return one(*in.Body.ID)
		}
		all()
		return nil
	})
}
