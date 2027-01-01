// SPDX-License-Identifier: BSD-3-Clause

package operator

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/sineferro/libhootl/clock/duration"
)

type (
	lamp struct {
		Name   string   `json:"name" doc:"The 'lamp'."`
		On     *bool    `json:"on,omitempty"`
		Bright *float64 `json:"bright,omitempty" maximum:"1"`
	}
	lamps struct {
		All   []string `json:"all"`
		Of    colour   `json:"of"`
		For   float64  `json:"for"`
		Kinds map[string]string
	}
	colour struct {
		Hue string `json:"hue"`
	}
	ofLamp struct {
		ID int `path:"id" doc:"Its number."`
	}
	ofRoom struct {
		Room string `path:"room" pattern:"^[a-z]+$"`
	}
	ofList struct {
		Max int     `query:"max" default:"7" minimum:"1"`
		For float64 `query:"for" minimum:"0" maximum:"60"`
	}
	ofOther struct {
		Lamp string `query:"lamp" required:"true"`
		rest string
	}
)

func (o *ofOther) Resolve(c huma.Context) []error {
	u := c.URL()
	o.rest = u.RawQuery
	return nil
}

func (lamp) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	OneOf(s, "on", "bright")
	return s
}

// broken is a refusal of a program's own form.
type broken struct {
	Reason string `json:"reason"`
	Lamp   string `json:"lamp,omitempty"`
	Detail string `json:"detail,omitempty"`
}

func (broken) Error() string  { return "broken" }
func (broken) GetStatus() int { return http.StatusConflict }

func always(token string) func() string { return func() string { return token } }

func testConfig() Config {
	body := Reason{400, BadBody, "It cannot be."}
	const example = `{"name": "a", "on": true}`
	return Config{
		Info: huma.Info{Title: "lamps", Version: "v0"}, Token: "It is in a file.", Groups: []*huma.Tag{{Name: "Lamps"}},
		Names: map[reflect.Type]string{reflect.TypeFor[broken](): "Reason", reflect.TypeFor[colour](): "Shade"},
		Words: map[string][]string{"Lamps.all": {"a", "b"}, "Shade.hue": {"red"}, "Lamps.Kinds": {"old"}},
		Mend:  map[string]func(*huma.Schema){"Shade": func(s *huma.Schema) { s.Description = "A 'hue'." }},
		Refuse: func(err error) huma.StatusError {
			if no, is := errors.AsType[broken](err); is {
				return no
			}
			return Refusal{Status: 503, Reason: "stopping"}
		},
		Refusal: broken{}, Write: func(w io.Writer, v any) error { return json.MarshalWrite(w, v, json.Deterministic(true)) },
		Calls: []Call{
			{Method: "GET", Path: "/v0/openapi.json", ID: "openapi", Do: Reference()},
			{Method: "GET", Path: "/v0/lamps", ID: "list", Group: "Lamps", Refuses: []Reason{body},
				Do: Gives(func(_ context.Context, in *ofList) (map[string]any, error) {
					return map[string]any{"max": in.Max, "for": in.For}, nil
				})},
			{Method: "PUT", Path: "/v0/lamps", ID: "set", Example: example, Refuses: []Reason{body}, Size: 100,
				Do: Gives(func(_ context.Context, in *Body[lamp]) (lamp, error) { return in.Body, nil })},
			{Method: "DELETE", Path: "/v0/lamps/{id}", ID: "delete", Refuses: []Reason{body},
				Do: Does(func(_ context.Context, in *ofLamp) error {
					switch in.ID {
					case 1:
						return broken{Reason: "stuck", Lamp: "one"}
					case 2:
						return errors.New("another")
					}
					return nil
				})},
			{Method: "GET", Path: "/v0/rooms/{room}", ID: "room", Refuses: []Reason{body},
				Do: Gives(func(context.Context, *ofRoom) (lamps, error) { return lamps{}, nil })},
			{Method: "GET", Path: "/v0/other", ID: "other", Refuses: []Reason{body}, AnyQuery: true, Else: "Of the other.",
				Do: Gives(func(_ context.Context, in *ofOther) (string, error) { return in.rest, nil })},
			{Method: "GET", Path: "/v0/names", ID: "names",
				Do: Gives(func(context.Context, *struct{}) (string, error) { return "\xff", nil })},
		},
	}
}

const testToken = "a-token"

func TestCalls(t *testing.T) {
	h := New(testConfig()).Handler(Tokens{Admin: always(testToken)})
	for _, c := range []struct {
		name, method, path, body string
		status                   int
		answer                   string
	}{
		{"a default", "GET", "/v0/lamps", ``, 200, `{"for":0,"max":7}`},
		{"a query", "GET", "/v0/lamps?max=2&for=1.5", ``, 200, `{"for":1.5,"max":2}`},
		{"a name twice", "GET", "/v0/lamps?max=2&max=2", ``, 400, `{"reason":"bad-body","detail":"max: expected one value"}`},
		{"an empty value", "GET", "/v0/lamps?max=", ``, 400, `{"reason":"bad-body","detail":"max: expected one value"}`},
		{"a name alone", "GET", "/v0/lamps?max", ``, 400, `{"reason":"bad-body","detail":"max: expected one value"}`},
		{"a name that is not known", "GET", "/v0/lamps?min=1", ``, 400,
			`{"reason":"bad-body","detail":"there is a name in the query that this call does not have"}`},
		{"a broken query", "GET", "/v0/lamps?max=%zz", ``, 400, `{"reason":"bad-body","detail":"the query cannot be read"}`},
		{"no number", "GET", "/v0/lamps?max=x", ``, 400, `{"reason":"bad-body","detail":"max: expected integer"}`},
		{"too small", "GET", "/v0/lamps?max=0", ``, 400, `{"reason":"bad-body","detail":"max: expected number >= 1"}`},
		{"NaN", "GET", "/v0/lamps?for=NaN", ``, 400, `{"reason":"bad-body","detail":"for: expected number"}`},
		{"a number of Go's alone", "GET", "/v0/lamps?for=0x1p2", ``, 400,
			`{"reason":"bad-body","detail":"for: expected number"}`},

		{"a body", "PUT", "/v0/lamps", `{"name": "a", "bright": 1}`, 200, `{"name":"a","bright":1}`},
		{"null is as left out", "PUT", "/v0/lamps", `{"name": "a", "on": true, "bright": null}`, 200, `{"name":"a","on":true}`},
		{"a value out of its range", "PUT", "/v0/lamps", `{"name": "a", "bright": 2}`, 400,
			`{"reason":"bad-body","detail":"bright: expected number <= 1"}`},
		{"a member missing", "PUT", "/v0/lamps", `{"on": true}`, 400,
			`{"reason":"bad-body","detail":"expected required property name to be present"}`},
		{"a member that must be there is null", "PUT", "/v0/lamps", `{"name": null, "on": true}`, 400,
			`{"reason":"bad-body","detail":"expected required property name to be present"}`},
		{"none of those", "PUT", "/v0/lamps", `{"name": "a"}`, 400,
			`{"reason":"bad-body","detail":"expected exactly one of on, bright"}`},
		{"both of those", "PUT", "/v0/lamps", `{"name": "a", "on": true, "bright": 1}`, 400,
			`{"reason":"bad-body","detail":"expected exactly one of on, bright"}`},
		{"an unknown member", "PUT", "/v0/lamps", `{"name": "a", "on": true, "by": 1}`, 400,
			`{"reason":"bad-body","detail":"there is a member that this call does not have"}`},
		{"a member twice", "PUT", "/v0/lamps", `{"name": "a", "name": "a", "on": true}`, 400,
			`{"reason":"bad-body","detail":"expected one JSON object that has no member twice"}`},
		{"another type", "PUT", "/v0/lamps", `{"name": 1, "on": true}`, 400,
			`{"reason":"bad-body","detail":"name: expected string"}`},
		{"no body", "PUT", "/v0/lamps", ``, 400, `{"reason":"bad-body","detail":"the body is missing"}`},
		{"no JSON", "PUT", "/v0/lamps", `name`, 400,
			`{"reason":"bad-body","detail":"expected one JSON object that has no member twice"}`},
		{"no object", "PUT", "/v0/lamps", `null`, 400,
			`{"reason":"bad-body","detail":"expected one JSON object that has no member twice"}`},
		{"as large as may be", "PUT", "/v0/lamps", `{"name": "a", "on": true}` + strings.Repeat(" ", 75), 200,
			`{"name":"a","on":true}`},
		{"too large", "PUT", "/v0/lamps", `{"name": "a", "on": true}` + strings.Repeat(" ", 76), 413, `{"reason":"too-large"}`},

		{"no answer", "DELETE", "/v0/lamps/3", ``, 204, ``},
		{"a name in a path that is none", "DELETE", "/v0/lamps/x", ``, 400,
			`{"reason":"bad-body","detail":"id: expected integer"}`},
		{"a refusal of the program's", "DELETE", "/v0/lamps/1", ``, 409, `{"reason":"stuck","lamp":"one"}`},
		{"an error of the program's", "DELETE", "/v0/lamps/2", ``, 503, `{"reason":"stopping"}`},

		{"any query", "GET", "/v0/other?lamp=a&b=1&b=", ``, 200, `"lamp=a&b=1&b="`},
		{"without what it needs", "GET", "/v0/other?b=1", ``, 400, `{"reason":"bad-body","detail":"lamp: expected a value"}`},

		{"an answer that JSON does not have", "GET", "/v0/names", ``, 500, `{"reason":"broken-answer"}`},

		{"another method", "POST", "/v0/lamps", `{}`, 405, `{"reason":"no-method"}`},
		{"another path", "GET", "/v0/nothing", ``, 404, `{"reason":"no-route"}`},
		{"two slashes", "GET", "/v0//lamps", ``, 404, `{"reason":"no-route"}`},
		{"a way up", "GET", "/v0/rooms/../lamps", ``, 404, `{"reason":"no-route"}`},
		{"a slash at the end", "GET", "/v0/lamps/", ``, 404, `{"reason":"no-route"}`},
		{"no path", "OPTIONS", "*", ``, 404, `{"reason":"no-route"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, chunked := range []bool{false, true} {
				r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
				if chunked {
					r.ContentLength = -1
				}
				r.Header.Set("Authorization", "Bearer "+testToken)
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded") // as curl -d does
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != c.status || w.Body.String() != c.answer {
					t.Errorf("%d %s, want %d %s", w.Code, w.Body, c.status, c.answer)
				}
				if kind := w.Header().Get("Content-Type"); c.answer != "" && kind != "application/json" {
					t.Errorf("it is of the type %q", kind)
				}
				if allow := w.Header().Get("Allow"); c.status == 405 && allow != "GET, HEAD, PUT" {
					t.Errorf("it takes %q", allow)
				}
			}
		})
	}
}

// The path decides which call is meant, and then the method. So a fixed name is never taken for an {id}.
func TestAFixedNameBesideAnOpenOne(t *testing.T) {
	type ofNode struct {
		ID string `path:"id"`
	}
	open := func(_ context.Context, in *ofNode) (string, error) { return "node " + in.ID, nil }
	fixed := func(context.Context, *struct{}) (string, error) { return "reset", nil }
	for _, c := range []struct {
		open, fixed string
		want        map[string]string // by the method and the path
	}{
		{"POST", "POST", map[string]string{"POST reset": `200 "reset"`, "POST a": `200 "node a"`,
			"POST a%2Fb": `200 "node a/b"`, "GET reset": `405 {"reason":"no-method"} POST`}},
		{"GET", "POST", map[string]string{"POST reset": `200 "reset"`, "GET a": `200 "node a"`,
			"GET reset": `405 {"reason":"no-method"} POST`, "POST a": `405 {"reason":"no-method"} GET, HEAD`}},
	} {
		all := testConfig()
		all.Mend, all.Words = nil, nil
		all.Calls = []Call{
			{Method: c.open, Path: "/v0/node/{id}", ID: "node", Refuses: []Reason{{400, BadBody, ""}}, Do: Gives(open)},
			{Method: c.fixed, Path: "/v0/node/reset", ID: "node-reset", Do: Gives(fixed)},
		}
		a := New(all)
		for ask, want := range c.want {
			method, name, _ := strings.Cut(ask, " ")
			w := sends(a, method, "/v0/node/"+name, nil)
			if got := strings.TrimSpace(fmt.Sprint(w.Code, " ", w.Body, " ", w.Header().Get("Allow"))); got != want {
				t.Errorf("%s beside %s: %s gives %s, want %s", c.fixed, c.open, ask, got, want)
			}
		}
	}
}

// The middleware of a call may pass on another context than it was given.
func TestRefusalsBehindAMiddleware(t *testing.T) {
	type key struct{}
	valued := func(do Doer) Doer {
		return func(a *API, op huma.Operation) {
			op.Middlewares = append(op.Middlewares, func(c huma.Context, next func(huma.Context)) {
				next(huma.WithValue(huma.WithValue(c, key{}, 1), key{}, "\xff"))
			})
			do(a, op)
		}
	}
	c := testConfig()
	c.Mend, c.Words = nil, nil
	c.Calls = []Call{
		{Method: "PUT", Path: "/v0/lamps", ID: "set", Example: `{"name": "a", "on": true}`, Refuses: []Reason{{400, BadBody, ""}},
			Do: valued(Does(func(context.Context, *Body[lamp]) error { return nil }))},
		{Method: "GET", Path: "/v0/value", ID: "value",
			Do: valued(Gives(func(ctx context.Context, _ *struct{}) (any, error) { return ctx.Value(key{}), nil }))},
	}
	a := New(c)
	for _, c := range []struct{ method, path, body, want string }{
		{"PUT", "/v0/lamps", `{"on": 1}`, `400 {"reason":"bad-body","detail":"expected required property name to be present; ` +
			`on: expected boolean"}`},
		{"GET", "/v0/value", "", `500 {"reason":"broken-answer"}`},
	} {
		w := sends(a, c.method, c.path, strings.NewReader(c.body))
		if got := fmt.Sprint(w.Code, " ", strings.TrimSpace(w.Body.String())); got != c.want {
			t.Errorf("%s gives %s, want %s", c.path, got, c.want)
		}
	}
}

// A Config needs only its Info and its Calls. What it leaves out is this package's own.
func TestDefaults(t *testing.T) {
	gives := func(v any, err error) Doer {
		return Gives(func(context.Context, *struct{}) (any, error) { return v, err })
	}
	a := New(Config{Info: huma.Info{Title: "t", Version: "v0"}, Calls: []Call{
		{Method: "GET", Path: "/v0/good", ID: "good", Do: gives(map[string][]int{"b": nil, "a": {1}}, nil)},
		{Method: "GET", Path: "/v0/refused", ID: "refused", Refuses: []Reason{{409, "stuck", ""}},
			Do: gives(nil, Refusal{409, "stuck", "It is."})},
		{Method: "GET", Path: "/v0/broken", ID: "broken", Do: gives(nil, errors.New("a secret"))},
		{Method: "GET", Path: "/v0/none", ID: "none", Do: gives("\xff", nil)},
	}})
	for path, want := range map[string]string{
		"good":    `200 {"a":[1],"b":[]}`,
		"refused": `409 {"reason":"stuck","detail":"It is."}`,
		"broken":  `500 {"reason":"internal-error"}`,
		"none":    `500 {"reason":"broken-answer"}`,
		"nothing": `404 {"reason":"no-route"}`,
	} {
		w := httptest.NewRecorder()
		a.Open().ServeHTTP(w, httptest.NewRequest("GET", "/v0/"+path, nil))
		if got := fmt.Sprint(w.Code, " ", w.Body); got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
	if at(a.Document(), "components", "schemas", "Refusal", "properties", "reason") == nil {
		t.Error("the document does not describe the refusal")
	}
}

func TestToken(t *testing.T) {
	for _, c := range []struct {
		token, given string
		status       int
	}{
		{testToken, "Bearer a-token", 200}, {testToken, "bearer a-token", 200}, {testToken, "BEARER a-token", 200},
		{testToken, "", 401}, {testToken, "a-token", 401}, {testToken, "Basic a-token", 401}, {testToken, "Bearer another", 401},
		{testToken, "Bearer", 401}, {"", "Bearer ", 401}, {"", "Bearer", 401},
	} {
		for _, path := range []string{"/v0/lamps", "/v0/nothing"} {
			r := httptest.NewRequest("GET", path, nil)
			r.Header.Set("Authorization", c.given)
			w := httptest.NewRecorder()
			New(testConfig()).Handler(Tokens{Admin: always(c.token)}).ServeHTTP(w, r)
			if refused := w.Code == 401; refused != (c.status == 401) {
				t.Errorf("%q for %q at %s: %d", c.given, c.token, path, w.Code)
			} else if refused && (w.Body.Len() > 0 || w.Header().Get("WWW-Authenticate") != "Bearer") {
				t.Errorf("%q: %s %v", c.given, w.Body, w.Header())
			}
		}
	}
}

type gone struct{ http.ResponseWriter }

func (gone) Write([]byte) (int, error) { return 0, errors.New("the client has gone") }

func TestAClientThatHasGoneIsNoPanic(t *testing.T) {
	for _, path := range []string{"/v0/lamps", "/v0/lamps?max=0", "/v0/nothing"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Authorization", "Bearer "+testToken)
		New(testConfig()).Handler(Tokens{Admin: always(testToken)}).ServeHTTP(gone{httptest.NewRecorder()}, r)
	}
}

// asked is an answer that has when the client has to have sent its body.
type asked struct {
	*httptest.ResponseRecorder
	until []time.Time
}

func (a *asked) SetReadDeadline(t time.Time) error { a.until = append(a.until, t); return nil }

// The limit is of the body alone: an act may take longer than that.
func TestABodyHasALimitOfTime(t *testing.T) {
	r := httptest.NewRequest("PUT", "/v0/lamps", strings.NewReader(`{"name": "a", "on": true}`))
	r.Header.Set("Authorization", "Bearer "+testToken)
	w := &asked{ResponseRecorder: httptest.NewRecorder()}
	before := time.Now()
	New(testConfig()).Handler(Tokens{Admin: always(testToken)}).ServeHTTP(w, r)
	if len(w.until) != 2 || w.until[0].Before(before.Add(bodyIn)) || w.until[0].After(time.Now().Add(bodyIn)) ||
		!w.until[1].IsZero() {
		t.Errorf("a body that begins at %v has until %v", before, w.until)
	}
}

// stalled is a body whose client has stopped sending.
type stalled struct{ err error }

func (s stalled) Read([]byte) (int, error) { return 0, s.err }

func TestABodyThatDoesNotCome(t *testing.T) {
	a := New(testConfig())
	for err, want := range map[error]string{
		os.ErrDeadlineExceeded: `408 {"reason":"too-late"}`,
		io.ErrUnexpectedEOF:    `400 {"reason":"bad-body","detail":"the body cannot be read"}`,
	} {
		w := sends(a, "PUT", "/v0/lamps", stalled{err})
		if got := fmt.Sprint(w.Code, " ", w.Body); got != want {
			t.Errorf("%v: %s, want %s", err, got, want)
		}
	}
	const says = "Request Timeout, with one of these reasons:\n\n- `too-late`: The body did not come within 30 seconds."
	paths := at(a.Document(), "paths")
	if got := at(paths, "/v0/lamps", "put", "responses", "408", "description"); got != says {
		t.Errorf("the document says %v", got)
	}
	if got := at(paths, "/v0/lamps", "get", "responses", "408"); got != nil {
		t.Errorf("a call without a body has %v", got)
	}
}

func sends(a *API, method, path string, body io.Reader) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, body)
	r.Header.Set("Authorization", "Bearer "+testToken)
	w := httptest.NewRecorder()
	a.Handler(Tokens{Admin: always(testToken)}).ServeHTTP(w, r)
	return w
}

// A detail names what the document names, and has nothing of what was sent.
func TestDetails(t *testing.T) {
	type (
		part struct {
			Size *int `json:"size,omitempty" minimum:"1"`
		}
		all struct {
			Mail  string           `json:"mail,omitempty" format:"email"`
			Link  string           `json:"link,omitempty" format:"uri"`
			Word  string           `json:"word,omitempty" enum:"a,b"`
			Count int              `json:"count,omitempty"`
			Small int8             `json:"small,omitempty"`
			Parts []part           `json:"parts,omitempty"`
			By    map[string]part  `json:"by,omitempty"`
			Is    map[string]*bool `json:"is,omitempty"`
			Part  part             `json:"part,omitzero"`
			Range string           `json:"range,omitempty"`
			Texts map[string]string
		}
		ofAll struct {
			ID   int               `path:"id"`
			Wait duration.Duration `query:"wait"`
			Body all
		}
	)
	c := testConfig()
	c.Mend = nil
	c.Words = map[string][]string{"All.range": {"near"}, "All.Texts": {"far"}}
	c.Calls = []Call{{Method: "PUT", Path: "/v0/{id}", ID: "all", Example: `{"Texts": {}}`, Refuses: []Reason{{400, BadBody, ""}},
		Do: Does(func(context.Context, *ofAll) error { return nil })}}
	a := New(c)
	const unknown = "there is a member that this call does not have"
	for _, c := range []struct{ path, body, want string }{
		{"1", `{"Texts": {}, "part": {"size": null}}`, ""},
		{"secret", `{"Texts": {}}`, "id: expected integer"},
		{"1?wait=secret", `{"Texts": {}}`, "wait: expected string to be a length of time, such as 30s"},
		{"1?secret=1", `{"Texts": {}}`, "there is a name in the query that this call does not have"},
		{"1", `{"secret`, "expected one JSON object that has no member twice"},
		{"1", `{"Texts": {}, "secret": 1, "secrets": 2}`, unknown},
		{"1", `{"texts": {}, "Texts": {}}`, unknown},
		{"1", `{"Texts": {"secret": "secret"}}`, `Texts: expected value to be one of "far"`},
		{"1", `{"Texts": {}, "mail": "secret: secret"}`, "mail: expected string to be RFC 5322 email"},
		{"1", `{"Texts": {}, "link": ":secret"}`, "link: expected string to be RFC 3986 uri"},
		{"1", `{"Texts": {}, "word": "secret", "range": "secret"}`,
			`range: expected value to be one of "near"; word: expected value to be one of "a, b"`},
		{"1", `{"Texts": {}, "count": 1e30}`, "count: expected an integer in digits alone"},
		{"1", `{"Texts": {}, "count": 99999999999999999999}`, "count: expected a smaller number"},
		{"1", `{"Texts": {}, "small": 300}`, "small: expected number <= 127"},
		{"1", `{"Texts": {}, "count": 1e999}`, "there is a number that is too large"},
		{"1", `{"Texts": {}, "parts": [{}, {"size": 0}]}`, "parts[1].size: expected number >= 1"},
		{"1", `{"Texts": {}, "by": {"secret": {"size": 0}}}`, "by: expected number >= 1"},
		{"1", `{"Texts": {}, "by": {"[secret]": {"size": "x"}}}`, "by: expected integer"},
		{"1", `{"Texts": {}, "part": {"secret": 1}}`, "part: expected only members that it has"},
		{"1", `{"Texts": {}, "is": {"secret": 1}}`, "is: expected boolean"},
		{"1", `{"Texts": {}, "parts": [1, 1, 1, 1, 1, 1, 1]}`, "parts[0]: expected object; parts[1]: expected object; " +
			"parts[2]: expected object; parts[3]: expected object; parts[4]: expected object; and more"},
	} {
		w := sends(a, "PUT", "/v0/"+c.path, strings.NewReader(c.body))
		if c.want == "" {
			if w.Code != 204 {
				t.Errorf("%s: %d %s", c.body, w.Code, w.Body)
			}
			continue
		}
		var no Refusal
		err := json.Unmarshal(w.Body.Bytes(), &no)
		if err != nil || w.Code != 400 || no.Reason != BadBody || no.Detail != c.want {
			t.Errorf("%s %s: %d %s, want %s", c.path, c.body, w.Code, w.Body, c.want)
		}
	}
}

// A call can give its refusals another body, whoever makes them.
func TestRefused(t *testing.T) {
	c := testConfig()
	c.ReadOnly = "It may only read."
	c.Calls = c.Calls[:4]
	c.Mend, c.Words = nil, nil
	c.Calls[2].Refused = func(no huma.StatusError) any {
		own, is := no.(Refusal)
		return map[string]any{"status": no.GetStatus(), "own": is, "word": own.Reason}
	}
	c.Calls[2].Do = Gives(func(_ context.Context, in *Body[lamp]) (string, error) {
		if in.Body.Name == "\n" {
			return "\xff", nil
		}
		return "", broken{Reason: "stuck"}
	})
	h := New(c).Handler(Tokens{Admin: always(testToken), Readers: func() []string { return []string{readerToken} }})
	for _, c := range []struct {
		method, token, body string
		want                string
	}{
		{"PUT", testToken, `{"name": "a", "on": true}`, `409 {"own":false,"status":409,"word":""}`},
		{"PUT", testToken, `{"name": "\n", "on": true}`, `500 {"own":true,"status":500,"word":"broken-answer"}`},
		{"PUT", testToken, `{}`, `400 {"own":true,"status":400,"word":"bad-body"}`},
		{"PUT", readerToken, `{}`, `403 {"own":true,"status":403,"word":"read-only"}`},
		{"PATCH", testToken, `{}`, `405 {"own":true,"status":405,"word":"no-method"}`},
		{"PUT", "nobody", `{}`, `401 `},
	} {
		r := httptest.NewRequest(c.method, "/v0/lamps", strings.NewReader(c.body))
		r.Header.Set("Authorization", "Bearer "+c.token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if got := fmt.Sprint(w.Code, " ", w.Body); got != c.want {
			t.Errorf("%s %s as %s: %s, want %s", c.method, c.body, c.token, got, c.want)
		}
	}
}

// A call can choose its status, stream its body, and get at the writer that is below huma.
func TestAnswers(t *testing.T) {
	type answer struct {
		Status int
		Body   string
	}
	c := testConfig()
	c.Mend, c.Words = nil, nil
	c.Calls = []Call{
		{Method: "GET", Path: "/v0/next", ID: "next", Do: func(a *API, op huma.Operation) {
			op.Responses = map[string]*huma.Response{"204": {Description: "There is none."}}
			Answers(func(context.Context, *struct{}) (*answer, error) { return &answer{Status: 204}, nil })(a, op)
		}},
		{Method: "GET", Path: "/v0/file", ID: "file", Do: Answers(
			func(context.Context, *struct{}) (*huma.StreamResponse, error) {
				return &huma.StreamResponse{Body: func(c huma.Context) {
					_, w := humago.Unwrap(c)
					w.Header().Set("Content-Type", "text/plain")
					io.WriteString(w, "a file")
				}}, nil
			})},
		{Method: "GET", Path: "/v0/none", ID: "none", Do: Answers(
			func(context.Context, *struct{}) (*huma.StreamResponse, error) { return nil, broken{Reason: "stuck"} })},
	}
	a := New(c)
	for path, want := range map[string]string{"next": "204 application/json ", "file": "200 text/plain a file",
		"none": `409 application/json {"reason":"stuck"}`} {
		w := sends(a, "GET", "/v0/"+path, nil)
		if got := fmt.Sprint(w.Code, " ", w.Header().Get("Content-Type"), " ", w.Body); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
	responses := at(a.Document(), "paths", "/v0/next", "get", "responses")
	if at(responses, "204", "description") != "There is none." || at(responses, "200", "description") != "It is done." {
		t.Errorf("the document says %v", responses)
	}
}

// at is what a document has at a path, nil for nothing.
func at(v any, path ...string) any {
	for _, key := range path {
		m, _ := v.(map[string]any)
		v = m[key]
	}
	return v
}

func TestDocument(t *testing.T) {
	d := New(testConfig()).Document()
	schemas := []string{"components", "schemas"}
	for _, c := range []struct {
		path []string
		want string
	}{
		{append(schemas, "Lamp"), `{"additionalProperties":false,"type":"object","required":["name"],
			"oneOf":[{"required":["on"]},{"required":["bright"]}],"properties":{"name":{"type":"string","description":"The ` +
			"`lamp`" + `."},"on":{"type":"boolean"},"bright":{"type":"number","maximum":1}}}`},
		{append(schemas, "Lamps"), `{"type":"object","required":["all","of","for","Kinds"],"properties":{
			"all":{"type":"array","items":{"type":"string","enum":["a","b"]}},"of":{"$ref":"#/components/schemas/Shade"},
			"for":{"type":"number"},"Kinds":{"type":"object","additionalProperties":{"type":"string","enum":["old"]}}}}`},
		{append(schemas, "Shade"), `{"type":"object","description":"A ` + "`hue`" + `.","required":["hue"],
			"properties":{"hue":{"type":"string","enum":["red"]}}}`},
		{append(schemas, "ErrorModel"), `null`},
		{[]string{"paths", "/v0/lamps", "put", "x-max-body-bytes"}, `100`},
		{[]string{"paths", "/v0/lamps", "put", "requestBody"}, `{"required":true,"content":{"application/json":{
			"example":{"name":"a","on":true},"schema":{"$ref":"#/components/schemas/Lamp"}}}}`},
		{[]string{"paths", "/v0/lamps", "put", "responses", "413", "description"},
			`"Request Entity Too Large, with one of these reasons:\n\n- ` + "`too-large`" +
				`: The body has more than 100 bytes."`},
		{[]string{"paths", "/v0/lamps", "get", "responses", "400", "content", "application/json", "schema"},
			`{"$ref":"#/components/schemas/Reason","properties":{"reason":{"enum":["bad-body"]}}}`},
		{[]string{"paths", "/v0/lamps", "get", "responses", "413"}, `null`},
		{[]string{"paths", "/v0/lamps/{id}", "delete", "responses", "204"},
			`{"description":"It is done. There is no body."}`},
		{[]string{"paths", "/v0/lamps/{id}", "delete", "parameters"},
			`[{"name":"id","in":"path","required":true,"description":"Its number.","schema":{"type":"integer"}}]`},
		{[]string{"paths", "/v0/other", "get", "responses", "default"}, `{"description":"Of the other.","content":{
			"application/json":{"schema":{"$ref":"#/components/schemas/Reason"}}}}`},
		{[]string{"paths", "/v0/other", "get", "responses", "400", "content", "application/json", "schema"},
			`{"$ref":"#/components/schemas/Reason"}`},
		{[]string{"paths", "/v0/lamps", "get", "responses", "401", "headers", "WWW-Authenticate", "schema"},
			`{"const":"Bearer"}`},
	} {
		var want any
		if err := json.Unmarshal([]byte(c.want), &want); err != nil {
			t.Fatal(err)
		}
		if got := at(d, c.path...); !reflect.DeepEqual(got, want) {
			t.Errorf("%v is\n%v\nwant\n%v", c.path, got, want)
		}
	}
	s := Schema(Config{}, reflect.TypeFor[[]colour]())
	if !reflect.DeepEqual(at(s, "$defs", "Colour", "additionalProperties"), false) ||
		!reflect.DeepEqual(at(s, "items"), map[string]any{"$ref": "#/$defs/Colour"}) {
		t.Errorf("the schema of a file is %v", s)
	}
}

func TestNewPanics(t *testing.T) {
	for name, spoil := range map[string]func(*Config){
		"an example that is no body":        func(c *Config) { c.Calls[2].Example = `{"name": "a"}` },
		"parameters and no bad-body":        func(c *Config) { c.Calls[1].Refuses = nil },
		"a name in a path that is not said": func(c *Config) { c.Calls[4].Path = "/v0/rooms/{room}/{door}" },
		"words of a member that is not":     func(c *Config) { c.Words["Lamps.none"] = []string{"x"} },
		"words of a schema that is not":     func(c *Config) { c.Words["None.all"] = []string{"x"} },
		"a change of a schema that is not":  func(c *Config) { c.Mend["None"] = func(*huma.Schema) {} },
		"a path that ends in a slash":       func(c *Config) { c.Calls[1].Path = "/v0/lamps/" },
		"readers without a token":           func(c *Config) { c.Token, c.ReadOnly = "", "It may only read." },
		"a refusal without a detail": func(c *Config) {
			c.Refusal = struct {
				Reason string `json:"reason"`
			}{}
		},
		"two types of one name": func(c *Config) { c.Names[reflect.TypeFor[lamps]()] = "Lamp" },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("it is made")
				}
			}()
			c := testConfig()
			spoil(&c)
			New(c)
		})
	}
}

func TestNewWithoutExample(t *testing.T) {
	defer func() {
		if said := fmt.Sprint(recover()); !strings.Contains(said, "no example") {
			t.Errorf("New says %q", said)
		}
	}()
	c := testConfig()
	c.Calls[2].Example = ""
	New(c)
}

// What is taken has the members that the schema wants, and is read the same again.
func FuzzBody(f *testing.F) {
	for _, body := range []string{`{"name": "a", "on": true}`, `{"name": "a", "bright": 1e999}`, `{"name": null, "on": true}`,
		`{"name": "a", "on": true, "bright": null}`, `{"name": "a", "name": "b"}`, `[]`, `null`, ``,
		"{\"name\": \"\xff\"}"} {
		f.Add([]byte(body))
	}
	a := New(testConfig())
	f.Fuzz(func(t *testing.T, body []byte) {
		var is, again lamp
		if a.read(body, &is) != nil {
			return
		}
		if (is.On != nil) == (is.Bright != nil) {
			t.Errorf("%q is taken as %+v", body, is)
		}
		if b, err := json.Marshal(is); err != nil || a.read(b, &again) != nil || !reflect.DeepEqual(is, again) {
			t.Errorf("%q is %+v, and then %+v, %v", body, is, again, err)
		}
	})
}

// An error that is a refusal already, as one of a package that has calls of its own, needs no Refuse that knows it.
func TestARefusalOfAnotherType(t *testing.T) {
	asked := false
	for name, refuse := range map[string]func(error) huma.StatusError{"without a Refuse": nil,
		"with one": func(error) huma.StatusError { asked = true; return Refusal{Status: 500, Reason: "other"} }} {
		h := New(Config{Info: huma.Info{Title: "lamps", Version: "v0"}, Refuse: refuse, Calls: []Call{{
			Method: "GET", Path: "/a", ID: "a", Do: Does(func(context.Context, *struct{}) error {
				return fmt.Errorf("x: %w", broken{Reason: "stuck", Lamp: "one"})
			})}}}).Open()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/a", nil))
		if w.Code != 409 || w.Body.String() != `{"reason":"stuck","lamp":"one"}` || asked {
			t.Errorf("%s: %d %s, asked %v", name, w.Code, w.Body, asked)
		}
	}
}
