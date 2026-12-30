// SPDX-License-Identifier: BSD-3-Clause

// Package gqlguard answers GraphQL questions of clients that may ask for too much. It limits a question before the library that
// answers it, graph-gophers/graphql-go, looks at it, and while it is answered: how deep the question goes, how many things it
// visits, and how large its answer gets.
//
// Make a Schema with New, and answer each question with Ask. The resolvers have to help: before a resolver makes things, it has
// to count them with Budget.Visit, and it has to return long texts through Budget.Text. OverHTTP gives answers the form that
// GraphQL has over HTTP.
package gqlguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"regexp"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/graph-gophers/graphql-go"
	"github.com/graph-gophers/graphql-go/ast"
	wrong "github.com/graph-gophers/graphql-go/errors"
	"github.com/graph-gophers/graphql-go/trace/noop"
)

// The limits of every question. The limit of the answer is for the caller of New to choose.
const (
	// MaxDepth is how many fields may be within one another. The question by which clients read a schema has 15.
	MaxDepth = 16
	// MaxVisits is how many things the resolvers may count with Budget.Visit.
	MaxVisits = 30_000
	// MaxFields is how many fields a question may name. A fragment counts wherever it is used.
	MaxFields = 1000
	// MaxDefinitions is how many operations and fragments a question may have. For each operation, the library looks again at
	// every fragment that the operation uses, before it counts anything.
	MaxDefinitions = 16
)

const (
	fieldSize = 16
	// maxName is of bytes, and longer than any name of a schema or of a client's making.
	maxName = 255
	// freeNames is how many colons a question has for nothing. Each may give a field another name, by which it is answered once
	// more, wherever it is. So with each so many of them a visit counts for one more.
	freeNames = 16
	// freeLetters is how many letters names have for nothing beyond the usualName first ones of each. They are in the answer
	// wherever the field is, so with each so many of them too a visit counts for one more.
	freeLetters = 64
	usualName   = 20
	// maxTold is how many mistakes of a question are told.
	maxTold = 10
)

// Ask returns these errors for a question that asks for too much.
var (
	// ErrDeep is for a question that goes deeper than MaxDepth.
	ErrDeep = errors.New("gqlguard: the question goes too deep")
	// ErrMuch is for a question that is over any other limit.
	ErrMuch = errors.New("gqlguard: the question asks for too much")
)

// Mistakes is the error for a question that is not GraphQL or does not fit the schema. It has 10 mistakes at most.
type Mistakes []Mistake

func (Mistakes) Error() string { return "gqlguard: the question does not fit the schema" }

// Mistake is one mistake in a question, in the JSON form of GraphQL.
type Mistake struct {
	Message   string     `json:"message" doc:"What is wrong, for people. It may be another text in the next release."`
	Locations []Location `json:"locations,omitempty" doc:"Where in the question."`
}

// Location is a place in the text of a question.
type Location struct {
	Line   int `json:"line" doc:"The line, from 1."`
	Column int `json:"column" doc:"The column, from 1."`
}

// Fault is the error for a resolver that panicked. Of is the value of the panic.
type Fault struct{ Of any }

func (f Fault) Error() string { return fmt.Sprintf("gqlguard: a resolver panicked: %v", f.Of) }

// Schema answers questions. It is safe for concurrent use.
type Schema struct {
	schema *graphql.Schema
	answer int
}

// New makes a Schema from its text and the resolver of its root. An answer may have about as many bytes as answer says:
// Budget.Text counts the texts, and each field counts for 16 more. New panics if the text and the types of the resolvers do not
// fit together.
func New(schema string, root any, answer int) *Schema {
	return &Schema{graphql.MustParseSchema(schema, root, graphql.UseStringDescriptions(), graphql.MaxDepth(MaxDepth),
		graphql.MaxSelections(MaxFields), graphql.DisableFieldSelections(), graphql.Tracer(counting{}),
		graphql.MaxParallelism(1), // so that a question takes one processor at most
		graphql.Logger(quiet{}), graphql.PanicHandler(quiet{})), answer}
}

// AST returns the schema as the library has parsed it.
func (s *Schema) AST() *ast.Schema { return s.schema.AST() }

type asked struct{}

type question struct {
	budget *Budget
	about  any
}

// Ask answers a question. text is the question, and variables are the values of its variables. If the question has more than one
// operation, operation names the one to answer; otherwise it is "".
//
// Ask calls about once, with the budget of this question. The resolvers get its result from About. It has to give them the
// budget.
//
// The error is Mistakes, ErrDeep, ErrMuch, a Fault, or the error of ctx.
func (s *Schema) Ask(ctx context.Context, about func(*Budget) any, text, operation string,
	variables map[string]any) (json.RawMessage, error) {
	if definitions(text) > MaxDefinitions || dear(text, variables) {
		return nil, ErrMuch
	}
	ctx, refuse := context.WithCancelCause(ctx)
	defer refuse(nil)
	b := s.budget(text, refuse)
	answer := s.exec(context.WithValue(ctx, asked{}, question{b, about(b)}), text, operation, variables)
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	if err := why(answer.Errors); err != nil {
		return nil, err
	}
	return answer.Data, nil
}

// About returns, in a resolver, the value that the about function of Ask has made for this question. T is the type of that value.
func About[T any](ctx context.Context) T { return ctx.Value(asked{}).(question).about.(T) }

// exec has the library answer. It panics for some texts that are no GraphQL, as one with an escape that Go does not know. A panic
// of a resolver does not come this way: quiet takes it.
func (s *Schema) exec(ctx context.Context, text, operation string, variables map[string]any) (answer *graphql.Response) {
	defer func() {
		if recover() != nil {
			answer = &graphql.Response{Errors: []*wrong.QueryError{wrong.Errorf("the question cannot be read")}}
		}
	}()
	return s.schema.Exec(ctx, text, operation, variables)
}

// aside finds the texts and the comments of a question, which are not part of its structure. If a quote directly follows a text,
// even one that is not empty, the library reads a block of text from there.
var aside = regexp.MustCompile(`"(?:[^"\\\n]|\\.)*"(?:"(?s:\\"""|.)*?(?:"""|\z))?|#[^\r\n]*`)

// definitions counts the operations and fragments of a question, by the braces that are not within others.
func definitions(text string) int {
	n, depth := 0, 0
	for _, r := range aside.ReplaceAllString(text, " ") {
		switch r {
		case '{', '(', '[':
			if r == '{' && depth == 0 {
				n++
			}
			depth++
		case '}', ')', ']':
			depth--
		}
	}
	return n
}

// dear is whether the library would take long to check a question, which nothing stops once it has begun, not even that the
// client leaves. For each operation it looks at each use of a variable or a fragment and at each list, of a type too, and for
// each of those at what is in the variables. It writes long names into the mistakes that it finds, again for each.
func dear(text string, variables map[string]any) bool {
	bare := aside.ReplaceAllString(text, " ")
	for name := range names(bare) {
		if len(name) > maxName {
			return true
		}
	}
	uses := strings.Count(bare, "$") + strings.Count(bare, "...")
	looks := uses + strings.Count(bare, "[")
	return looks*definitions(text) > MaxFields ||
		looks*values(variables)+uses*strings.Count(text, `"`)/2 > MaxVisits
}

// values counts v and the values within it.
func values(v any) int {
	n := 1
	switch v := v.(type) {
	case []any:
		for _, in := range v {
			n += values(in)
		}
	case map[string]any:
		for _, in := range v {
			n += values(in)
		}
	}
	return n
}

// names finds the names and the numbers of a text.
func names(text string) iter.Seq[string] {
	return strings.FieldsFuncSeq(text, func(r rune) bool {
		return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// weight returns how much each visit of a question counts.
func weight(text string) int64 {
	text = aside.ReplaceAllString(text, " ") // texts may have colons
	long := 0
	for name := range names(text) {
		long += max(0, len(name)-usualName)
	}
	return 1 + int64(strings.Count(text, ":")/freeNames+long/freeLetters)
}

// why is the error for those of an answer.
func why(errs []*wrong.QueryError) error {
	var all Mistakes
	for _, e := range errs {
		if f, is := errors.AsType[Fault](e.Err); is {
			return f
		}
		switch {
		case e.Rule == "MaxDepthExceeded":
			return ErrDeep
		case e.Rule == "OverlapValidationLimitExceeded", errors.Is(e.Err, graphql.ErrTooManySelections):
			return ErrMuch
		}
		if e.Message == "graphql-ws protocol header is missing" { // which is of another way to ask
			e.Message = "no subscriptions are offered by the schema"
		}
		m := Mistake{Message: e.Message}
		for _, at := range e.Locations {
			m.Locations = append(m.Locations, Location(at))
		}
		if all = append(all, m); len(all) == maxTold {
			break
		}
	}
	if all == nil {
		return nil
	}
	return all
}

// Budget counts what one question costs. Once the budget is spent, Ask returns ErrMuch.
type Budget struct {
	each   int64 // how much one visit counts
	left   atomic.Int64
	room   atomic.Int64 // bytes left for the answer
	refuse context.CancelCauseFunc
}

func (s *Schema) budget(text string, refuse context.CancelCauseFunc) *Budget {
	b := &Budget{each: weight(text), refuse: refuse}
	b.left.Store(MaxVisits)
	b.room.Store(int64(s.answer))
	return b
}

// Visit counts n things that a resolver is about to make or to look at. If it returns false, the budget is spent: the resolver
// returns nothing, and does no more work. In a question that gives many fields other names, a thing counts more than once.
func (b *Budget) Visit(n int) bool {
	if b.left.Add(-b.each*int64(n)) >= 0 {
		return true
	}
	b.refuse(ErrMuch)
	return false
}

// Visited returns how much has been counted so far. It is for tests of resolvers.
func (b *Budget) Visited() int64 { return MaxVisits - b.left.Load() }

// fill counts n bytes into the answer.
func (b *Budget) fill(n int) {
	if b.room.Add(-int64(n)) < 0 {
		b.refuse(ErrMuch)
	}
}

// Text counts s into the size of the answer, and returns s.
func (b *Budget) Text(s string) string {
	b.fill(len(s))
	return s
}

// counting counts every field into the answer, and as visits those that are asked of the schema itself, which no resolver gives.
type counting struct{ noop.Tracer }

func (counting) TraceField(ctx context.Context, _, of, _ string, _ bool, _ map[string]any) (context.Context,
	func(*wrong.QueryError)) {
	b := ctx.Value(asked{}).(question).budget
	b.fill(fieldSize)
	if strings.HasPrefix(of, "__") {
		b.Visit(1)
	}
	return ctx, func(*wrong.QueryError) {}
}

// quiet leaves it to the caller of Ask to tell of a panic.
type quiet struct{}

func (quiet) LogPanic(context.Context, any) {}
func (quiet) MakePanicError(_ context.Context, of any) *wrong.QueryError {
	return &wrong.QueryError{Err: Fault{of}}
}
