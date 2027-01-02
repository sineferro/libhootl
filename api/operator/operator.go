// SPDX-License-Identifier: BSD-3-Clause

// Package operator builds the HTTP API by which a person or a program operates a running program. It adds to huma what such APIs
// share:
//
//   - tokens, also tokens that may only read
//   - a fixed word for the reason of every refusal
//   - requests that may only have members that the API knows, and answers that may get more members later
//   - acts that a client can schedule for later
//   - an OpenAPI document that describes all of this
//
// To use it, list the calls in a Config, and pass that to New. Then serve Handler, or Open where no token is needed.
//
// Huma creates its errors by functions that are global to the process. This package does not change them, because a program may
// serve two APIs. Each API turns the errors of huma into its own refusals just before they are written. So a program must not
// set huma.NewError or huma.NewErrorWithContext, as for an API of its own: the refusals here are made from what those make.
package operator

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
)

// The words of the refusals that this package makes. ReadOnly, Past and NoAct are three more.
const (
	NoRoute  = "no-route"
	NoMethod = "no-method"
	TooLarge = "too-large"
	TooLate  = "too-late" // the body did not come in time
	// BadBody is for a body, and also for a parameter of the path or the query, that is not as the document says.
	BadBody = "bad-body"
	// Busy means that too many clients wait for something already. The client may try again in a while.
	Busy = "busy"
	// BrokenAnswer means that the call was done, but Config.Write could not write its answer.
	BrokenAnswer = "broken-answer"
	// InternalError is for an error of a call that is not a Refusal, if Config.Refuse is nil.
	InternalError = "internal-error"
)

const (
	usualBody = 64 << 10
	bodyIn    = 30 * time.Second // for the body alone, as an act may take longer
)

// Refusal is the answer to a call that was not done. A call can return a Refusal as its error.
type Refusal struct {
	Status int    `json:"-"`
	Reason string `json:"reason" doc:"Why it came to nothing, a fixed word."`
	Detail string `json:"detail,omitempty" doc:"What is wrong, for a person. It is not always there, and its text may change."`
}

func (r Refusal) Error() string           { return "operator: " + r.Reason }
func (r Refusal) GetStatus() int          { return r.Status }
func (Refusal) ContentType(string) string { return jsonType }

const jsonType = "application/json"

// Config describes one API. Only Info and Calls are required.
type Config struct {
	Info huma.Info
	// Token describes the token in the document. "" means that the API needs no token: then the document has none, and the API is
	// served by Open.
	Token  string
	Groups []*huma.Tag
	Calls  []Call
	// ReadOnly describes the refusal of a token that may only read. "" means that the API has no such tokens.
	ReadOnly string

	// Names gives a type another name in the document. Use it where the name of the Go type says too little.
	Names map[reflect.Type]string
	// Words lists the texts that a member may have. The key is "Schema.member". For a member that is a list or a map, the texts
	// are those of its values. Use it for types of packages that do not know the API.
	Words map[string][]string
	// Mend changes schemas of such types. The key is the name of the schema.
	Mend map[string]func(*huma.Schema)

	// Refusal is an empty value of the type that Refuse returns, for the document. Its JSON must have the members reason and
	// detail. nil means the Refusal of this package.
	Refusal any
	// Refuse turns an error of a call into the refusal to write. It is not asked for an error that is one already: a Refusal, or
	// any other huma.StatusError. nil answers with status 500 and InternalError. The text of the error is then lost, so set
	// Refuse if you want to log it.
	Refuse func(error) huma.StatusError
	// Write writes an answer as JSON. nil means encoding/json/v2, with the members of a map in the order of their names.
	Write func(io.Writer, any) error
}

// API serves the calls of a Config. Make one with New.
type API struct {
	config   Config
	huma     huma.API
	paths    *http.ServeMux         // finds the path, and passes a request with a method of that path on to calling
	calling  *http.ServeMux         // finds the call
	calls    map[string]Call        // by their ids
	bodies   map[reflect.Type]*form // by the type of a pointer to each
	follows  map[string]bool        // the ids of the calls of Changes
	taking   []taking
	acts     []act
	fixed    map[string]bool // what the names of the calls without an {id} would be, if they were acts
	adds     reflect.Type    // the body of the call that schedules them, nil without one
	document any
}

// New makes an API. It panics if the calls, their types and their examples do not fit together, so that no request can find such
// a mistake later.
//
// The path of a request decides first, and then its method. An API may have the paths /v0/node/{id} and /v0/node/reset. A request
// for /v0/node/reset is then never one for the node "reset", whatever its method is.
func New(c Config) *API {
	if c.Token == "" && c.ReadOnly != "" {
		panic("operator: an API without tokens has none that may only read")
	}
	if c.Refusal == nil {
		c.Refusal = Refusal{}
	}
	if c.Refuse == nil {
		c.Refuse = func(error) huma.StatusError {
			return Refusal{Status: http.StatusInternalServerError, Reason: InternalError}
		}
	}
	if c.Write == nil {
		c.Write = func(w io.Writer, v any) error { return json.MarshalWrite(w, v, json.Deterministic(true)) }
	}
	a := &API{config: c, paths: http.NewServeMux(), calling: http.NewServeMux(), calls: map[string]Call{},
		bodies: map[reflect.Type]*form{}, follows: map[string]bool{}, fixed: map[string]bool{}}
	format := huma.Format{Marshal: a.write, Unmarshal: a.read}
	document := &huma.OpenAPI{OpenAPI: "3.1.0", Info: &c.Info, Tags: c.Groups,
		Components: &huma.Components{Schemas: registry(refs, c.Names)}}
	if c.Token != "" {
		document.Security = []map[string][]string{{"bearer": {}}}
		document.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
			"bearer": {Type: "http", Scheme: "bearer", Description: c.Token}}
	}
	a.huma = humago.New(a.calling, huma.Config{
		OpenAPI: document,
		// "json" is what huma looks for where a type is one of JSON's many.
		Formats: map[string]huma.Format{jsonType: format, "json": format}, DefaultFormat: jsonType,
		Transformers: []huma.Transformer{a.refused, a.written},
	})
	a.huma.UseMiddleware(a.ask)
	takes := map[string][]string{} // the methods of each path
	other := map[string]Call{}     // a call of each path, for another method
	for _, call := range c.Calls {
		if call.Path != path.Clean("/"+call.Path) {
			panic("operator: the path of " + call.ID + " ends in a slash, or has a part that is empty")
		}
		a.add(call)
		if at := other[call.Path]; at.Refused == nil {
			other[call.Path] = call
		}
		if takes[call.Path] = append(takes[call.Path], call.Method); call.Method == http.MethodGet {
			takes[call.Path] = append(takes[call.Path], http.MethodHead) // which net/http takes for a GET
		}
	}
	a.distinct()
	for at, methods := range takes {
		allow := strings.Join(slices.Sorted(slices.Values(methods)), ", ")
		a.paths.HandleFunc(at, func(w http.ResponseWriter, r *http.Request) {
			if slices.Contains(methods, r.Method) {
				a.calling.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Allow", allow)
			a.answer(w, other[at], Refusal{Status: http.StatusMethodNotAllowed, Reason: NoMethod})
		})
	}
	a.paths.HandleFunc("/", a.noRoute)
	a.describe()
	a.hold()
	return a
}

// Document returns the OpenAPI document of the API, as maps, lists and texts.
func (a *API) Document() any { return a.document }

func (a *API) answer(w http.ResponseWriter, c Call, r Refusal) {
	w.Header().Set("Content-Type", jsonType)
	w.WriteHeader(r.Status)
	a.write(w, c.refused(r)) //nolint:errcheck // it can be written
}

func (a *API) noRoute(w http.ResponseWriter, _ *http.Request) {
	a.answer(w, Call{}, Refusal{Status: http.StatusNotFound, Reason: NoRoute})
}

func (c Call) refused(no huma.StatusError) any {
	if c.Refused == nil {
		return no
	}
	return c.Refused(no)
}

// write ignores that a client has gone. Huma would panic.
func (a *API) write(w io.Writer, v any) error {
	text, is := v.(answer)
	if !is {
		var b bytes.Buffer
		if err := a.config.Write(&b, v); err != nil {
			return err
		}
		text = b.Bytes()
	}
	w.Write(text) //nolint:errcheck // as said
	return nil
}

// answer is an answer that is JSON already.
type answer []byte

// written turns an answer into JSON while the status can still change. If that fails later, huma panics.
func (a *API) written(c huma.Context, _ string, v any) (any, error) {
	var b bytes.Buffer
	if a.config.Write(&b, v) == nil {
		return answer(b.Bytes()), nil
	}
	return a.refuse(c, Refusal{Status: http.StatusInternalServerError, Reason: BrokenAnswer}), nil
}

func (a *API) refuse(c huma.Context, r Refusal) any {
	c.SetHeader("Content-Type", jsonType)
	inside(c).refused = r.Status
	return a.calls[c.Operation().OperationID].refused(r)
}

type inner = huma.Context // an embedded field named Context would hide the method Context

// answering is a request whose status can still change.
type answering struct {
	inner
	refused int
}

// inside returns the answering that ask put into c. The middleware of a call may have wrapped it since, as huma.WithValue does.
func inside(c huma.Context) *answering {
	for {
		if at, is := c.(*answering); is {
			return at
		}
		c = c.(interface{ Unwrap() huma.Context }).Unwrap()
	}
}

// Unwrap lets humago.Unwrap find the http.ResponseWriter of a call.
func (c *answering) Unwrap() huma.Context { return c.inner }

func (c *answering) SetStatus(status int) {
	if c.refused != 0 {
		status = c.refused
	}
	c.inner.SetStatus(status)
}

// ask refuses queries that huma accepts: a name that the call does not have, a name that is there twice, an empty value, and a
// number that JSON does not have, such as NaN.
func (a *API) ask(c huma.Context, next func(huma.Context)) {
	c = &answering{inner: c}
	if !a.calls[c.Operation().OperationID].AnyQuery {
		if says := wrongQuery(c); says != "" {
			no := &huma.ErrorDetail{Location: "query", Message: says}
			huma.WriteErr(a.huma, c, http.StatusBadRequest, "", no) //nolint:errcheck // the client may have gone
			return
		}
	}
	next(c)
}

// wrongQuery says what is wrong with the query of a call, or returns "" if nothing is. A call without parameters ignores its
// query.
func wrongQuery(c huma.Context) string {
	numbers := map[string]bool{}
	for _, p := range c.Operation().Parameters {
		if p.In == "query" {
			numbers[p.Name] = p.Schema.Type == huma.TypeNumber
		}
	}
	if len(numbers) == 0 {
		return ""
	}
	u := c.URL()
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "the query cannot be read"
	}
	for name := range q {
		if _, known := numbers[name]; !known {
			return "there is a name in the query that this call does not have"
		}
	}
	for _, name := range slices.Sorted(maps.Keys(q)) {
		switch values := q[name]; {
		case len(values) > 1 || values[0] == "":
			return name + ": expected one value"
		case numbers[name] && !isNumber(values[0]):
			return name + ": expected number"
		}
	}
	return ""
}

func isNumber(text string) bool {
	v := jsontext.Value(text)
	return v.IsValid() && v.Kind() == jsontext.KindNumber
}

// refused makes the body of a refusal, from an error of huma or of a call. It returns every other answer as it is.
func (a *API) refused(c huma.Context, _ string, v any) (any, error) {
	switch v := v.(type) {
	case *huma.ErrorModel:
		return a.refuse(c, refusalOf(v, c.Operation().Parameters)), nil
	case huma.StatusError:
		return a.calls[c.Operation().OperationID].refused(v), nil
	}
	return v, nil
}
