// SPDX-License-Identifier: BSD-3-Clause

// Package gqlcall lets the clients of an operator API ask it in GraphQL. It joins package operator, which makes the API, with
// package gqlguard, which answers questions: it has the two calls, the form of their answers, and what they refuse.
//
// Add Calls to those of the API, and serve the API through Handler. All of an answer is of one Moment, so a client can go on
// from it with the changes of the API. Nothing can be changed by a question.
package gqlcall

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sineferro/libhootl/api/gqlguard"
	"github.com/sineferro/libhootl/api/operator"
)

// Path is where questions are asked, by POST or by GET.
const Path = "/v0/graphql"

// Moment is what all of an answer is of.
type Moment struct {
	Run string    `json:"run" doc:"The run that 'seq' is of."`
	Now time.Time `json:"now" doc:"The simulated time that the answer is of."`
	Seq uint64    `json:"seq" doc:"The number of the newest event in the answer, as an 'after' for the changes."`
}

// Asker answers a question, as gqlguard.Schema.Ask does. Its errors are those of that method. Any other error goes to
// operator.Config.Refuse.
type Asker func(ctx context.Context, text, operation string, variables map[string]any) (jsontext.Value, Moment, error)

// Config is what the document of the API says of the calls, and who answers them.
type Config struct {
	Group, Summary string
	Text           string // says what can be asked, and where the schema is
	Example        string // a body, as JSON
	Ask            Asker  // nil if questions are switched off. The document has the calls all the same
}

// questionBody has the members that clients of GraphQL send.
type questionBody struct {
	Query         string         `json:"query" doc:"The question, in the language of GraphQL."`
	OperationName string         `json:"operationName,omitempty" doc:"The operation to answer, where the question has several."`
	Variables     map[string]any `json:"variables,omitempty" doc:"The values of the variables of the question, by name."`
	Extensions    map[string]any `json:"extensions,omitempty" doc:"What a client says beside that. Nothing is done with it."`
}

type questionQuery struct {
	Query         string `query:"query" required:"true" doc:"The question, in the language of GraphQL."`
	OperationName string `query:"operationName" doc:"The operation to answer, where the question has several."`
	Variables     string `query:"variables" doc:"The values of the variables of the question, as a JSON object."`
}

// answered has no members but those that GraphQL has for an answer.
type answered struct {
	Data       jsontext.Value `json:"data" doc:"The answer, in the form of the question."`
	Extensions Moment         `json:"extensions" doc:"What all of the answer is of."`
}

func (answered) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Properties["data"].Type = huma.TypeObject
	return s
}

// refused is a refusal with the member that GraphQL has for what is wrong.
type refused struct {
	status int
	Reason string            `json:"reason"`
	Detail string            `json:"detail,omitempty"`
	Errors gqlguard.Mistakes `json:"errors"`
}

func (r *refused) Error() string  { return "gqlcall: " + r.Reason }
func (r *refused) GetStatus() int { return r.status }

var refuses = []operator.Reason{
	{Status: http.StatusBadRequest, Word: operator.BadBody, Text: "The body or the query is not as this document says."},
	{Status: http.StatusBadRequest, Word: "bad-question", Text: "The question is not GraphQL, or does not fit the schema. " +
		"`errors` says where."},
	{Status: http.StatusBadRequest, Word: "too-deep", Text: "The question has more than " + strconv.Itoa(gqlguard.MaxDepth) +
		" fields within one another."},
	{Status: http.StatusBadRequest, Word: "too-much", Text: "The question asks for more than one question may."},
	{Status: http.StatusNotFound, Word: "graphql-off", Text: "No questions are answered here."},
	{Status: http.StatusServiceUnavailable, Word: "stopping", Text: "The program is being stopped."},
}

func refuse(word, detail string, mistakes gqlguard.Mistakes) error {
	i := slices.IndexFunc(refuses, func(r operator.Reason) bool { return r.Word == word })
	return &refused{refuses[i].Status, word, detail, mistakes}
}

// inGraphQL gives a refusal its errors. The refusal may also be of package operator, or of a type of the API.
func inGraphQL(no huma.StatusError) any {
	is, own := no.(*refused)
	if !own {
		is = new(refused)
		if b, err := json.Marshal(no); err != nil || json.Unmarshal(b, is) != nil {
			is.Reason = operator.InternalError
		}
	}
	if is.Errors == nil {
		text := is.Detail
		for _, r := range refuses {
			if r.Word == is.Reason {
				text = cmp.Or(text, r.Text)
			}
		}
		is.Errors = gqlguard.Mistakes{{Message: cmp.Or(text, "It was refused: "+is.Reason+".")}}
	}
	return is
}

// Calls returns the calls that ask a question, by POST with the ID graphql and by GET with the ID graphql-get. A token that may
// only read is enough for both.
func Calls(c Config) []operator.Call {
	byPost := operator.Call{Method: http.MethodPost, Path: Path, ID: "graphql", Group: c.Group, Summary: c.Summary, Text: c.Text,
		Example: c.Example, Readers: true, Refuses: refuses, Refused: inGraphQL,
		Do: operator.Gives(func(ctx context.Context, in *operator.Body[questionBody]) (answered, error) {
			return c.answer(ctx, in.Body.Query, in.Body.OperationName, in.Body.Variables)
		})}
	byGet := byPost
	byGet.Method, byGet.ID, byGet.Example = http.MethodGet, "graphql-get", ""
	byGet.Do = operator.Gives(func(ctx context.Context, in *questionQuery) (answered, error) {
		var variables map[string]any
		if in.Variables != "" && json.Unmarshal([]byte(in.Variables), &variables) != nil {
			return answered{}, refuse(operator.BadBody, "variables: expected a JSON object", nil)
		}
		return c.answer(ctx, in.Query, in.OperationName, variables)
	})
	return []operator.Call{byPost, byGet}
}

func (c Config) answer(ctx context.Context, text, operation string, variables map[string]any) (answered, error) {
	if c.Ask == nil {
		return answered{}, refuse("graphql-off", "", nil)
	}
	data, moment, err := c.Ask(ctx, text, operation, variables)
	mistakes, are := errors.AsType[gqlguard.Mistakes](err)
	switch {
	case err == nil:
		return answered{data, moment}, nil
	case ctx.Err() != nil: // by the end of the program. If the client has gone, nobody reads this
		return answered{}, refuse("stopping", "", nil)
	case are:
		return answered{}, refuse("bad-question", "", mistakes)
	case errors.Is(err, gqlguard.ErrDeep):
		return answered{}, refuse("too-deep", "", nil)
	case errors.Is(err, gqlguard.ErrMuch):
		return answered{}, refuse("too-much", "", nil)
	}
	return answered{}, err
}

// Handler serves an API that has the calls. What is answered at Path gets the form that GraphQL has over HTTP.
func Handler(api http.Handler) http.Handler {
	questions := gqlguard.OverHTTP(api, nil)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == Path {
			questions.ServeHTTP(w, r)
			return
		}
		api.ServeHTTP(w, r)
	})
}
