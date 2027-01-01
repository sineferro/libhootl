// SPDX-License-Identifier: BSD-3-Clause

package operator

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"reflect"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sineferro/libhootl/api/eventlog"
)

// Call is one call of an API: what the call does, and what the document says of it. The texts are Markdown.
type Call struct {
	Method, Path string
	ID           string // the operation ID in the document: use the words of the path
	Group        string // the name of one of Config.Groups
	Summary      string
	Text         string
	Example      string   // an example of the body, as JSON. A call with a body needs one
	Size         int64    // the most bytes that the body may have, 0 for 64 KiB
	Refuses      []Reason // with BadBody if the call has parameters, and without TooLarge, TooLate and ReadOnly, which New adds
	Else         string   // describes a refusal with any other status, "" if there is none
	AnyQuery     bool     // true if the query may have names that the input does not have
	Readers      bool     // true if a token that may only read is enough
	// Refused makes the body of each refusal of this call, those of this package too. nil writes the refusal itself. A refused
	// token has no body in any case.
	Refused func(huma.StatusError) any
	Do      Doer
}

// Reason is one word that a refusal can have, with its status. Text explains it in the document.
type Reason struct {
	Status     int
	Word, Text string
}

// Doer registers what a call does. Make one with Gives, Does, Answers, Changes, Act, Schedules, Clears or Reference.
//
// To add to the operation of huma, such as a middleware or the description of a response, wrap a Doer in a function that changes
// the operation and then calls the Doer.
type Doer func(*API, huma.Operation)

// Body is the input of a call that takes a body and has no parameters.
type Body[B any] struct{ Body B }

type reply[O any] struct{ Body O }

// Gives makes a call that answers with the result of do, as JSON. I is an input struct of huma.
func Gives[I, O any](do func(context.Context, *I) (O, error)) Doer {
	return Answers(func(ctx context.Context, in *I) (*reply[O], error) {
		v, err := do(ctx, in)
		return &reply[O]{v}, err
	})
}

// Does makes a call whose answer has no body.
func Does[I any](do func(context.Context, *I) error) Doer {
	return Answers(func(ctx context.Context, in *I) (*struct{}, error) { return nil, do(ctx, in) })
}

// Answers makes a call that chooses more of its answer than a JSON body. O is an output struct of huma: it can have a status,
// headers, or a body that is a stream.
func Answers[I, O any](do func(context.Context, *I) (*O, error)) Doer {
	return func(a *API, op huma.Operation) {
		huma.Register(a.huma, op, func(ctx context.Context, in *I) (*O, error) {
			out, err := do(ctx, in)
			if err != nil {
				return nil, a.refusal(err)
			}
			return out, nil
		})
		if body, is := reflect.TypeFor[I]().FieldByName("Body"); is {
			a.bodies[reflect.PointerTo(body.Type)] = nil // hold makes it, once the schemas are whole
			a.taking = append(a.taking, taking{op.OperationID, body.Type})
		}
	}
}

// refusal turns an error of a call into the refusal to write. One that is a refusal already is written as it is.
func (a *API) refusal(err error) huma.StatusError {
	if no, is := errors.AsType[huma.StatusError](err); is {
		return no
	}
	return a.config.Refuse(err)
}

// Changes makes a call that gives the events of a log to clients that follow it. log is the Answer of an eventlog.Log, or calls
// it. A wrong wait is refused as BadBody, and a client for which there is no place to wait as Busy, which the document then has.
func Changes[E any](log func(context.Context, eventlog.Query) (eventlog.Changes[E], error)) Doer {
	return func(a *API, op huma.Operation) {
		a.follows[op.OperationID] = true
		Gives(func(ctx context.Context, in *eventlog.Query) (eventlog.Changes[E], error) {
			c, err := log(ctx, *in)
			switch {
			case errors.Is(err, eventlog.ErrWait):
				err = Refusal{http.StatusBadRequest, BadBody, "wait: expected a length of time from 0s to 1m"}
			case errors.Is(err, eventlog.ErrBusy):
				err = Refusal{Status: http.StatusServiceUnavailable, Reason: Busy}
			}
			return c, err
		})(a, op)
	}
}

// Reference makes a call that answers with the document of the API.
func Reference() Doer {
	return func(a *API, op huma.Operation) {
		Gives(func(context.Context, *struct{}) (map[string]any, error) { return a.document.(map[string]any), nil })(a, op)
	}
}

func (a *API) add(c Call) {
	size := cmp.Or(c.Size, usualBody)
	op := huma.Operation{OperationID: c.ID, Method: c.Method, Path: c.Path, Summary: c.Summary, Description: c.Text,
		Tags: []string{c.Group}, MaxBodyBytes: size, BodyReadTimeout: bodyIn,
		SkipValidateBody: true, // read does that, as huma does not know of a member that is null or in other letters
	}
	a.guard(&c, &op)
	a.calls[c.ID] = c
	c.Do(a, op)
	a.complete(c, size)
}
