// SPDX-License-Identifier: BSD-3-Clause

// Package service is a small Redfish service for a simulator that tools log in to: it stands in for the controller of a device,
// so that software which manages hardware can be tried against it. It is no service for real hardware.
//
// The resources are not captured but made: the program gives a Tree that has them, as they are at one instant, and says what an
// action or a PATCH does. The service has what every Redfish service has around them: the versions, the service root, odata and
// $metadata, logins by Basic authentication and by sessions, the accounts and three roles, ETags, $expand and $select, and errors
// that are messages of DMTF's Base registry. It knows nothing of what the resources are about.
//
// Only $expand and $select can be asked for. Another parameter that begins with $ is refused, and one that does not is ignored,
// as Redfish has it. Accounts are read-only, and there are no events and no tasks.
//
// Serve the handler by net/httpserver with TLS, as passwords and tokens come with each request. That package also limits the
// connections and the time of a request.
package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/encoding/jsondoc"
	"github.com/sineferro/libhootl/redfish"
)

// The limits of the service.
const (
	// MaxBody is how many bytes the body of a request may have.
	MaxBody = 64 << 10
	// MaxSessions is how many sessions there are at a time.
	MaxSessions = 32
	// SessionTimeout is how long a session that is not used lasts.
	SessionTimeout = 30 * time.Minute
	// MaxExpandLevels is the most that $levels may be.
	MaxExpandLevels = 6
	// MaxExpandBodies is how many references one $expand may replace.
	MaxExpandBodies = 1024
	// MaxExpandBytes is how many bytes the answer to an $expand may have.
	MaxExpandBytes = 4 << 20
)

const (
	rootPath     = "/redfish/v1"
	odataPath    = rootPath + "/odata"
	metadataPath = rootPath + "/$metadata"
	sessionsPath = redfish.StandardSessions
)

// Tree has the resources of a service as they are at one instant. Nothing of it changes, so one request sees one state.
type Tree interface {
	// Resource returns the resource at an absolute path without a slash at its end, such as /redfish/v1/Managers/1, as a value
	// that encoding/json writes, with its @odata.id and @odata.type. patchable says that a PATCH may be sent to it. ok is false
	// if there is none.
	//
	// The resource at /redfish/v1 has what the program adds to the service root, above all the links to its own resources.
	// SessionService, AccountService and what is below them are the service's, and are not asked for.
	Resource(path string) (body any, patchable, ok bool)
}

// Config says what a service has.
type Config struct {
	// Tree returns the resources as they are now. It is called once for a request, and once more for a PATCH with If-Match. It
	// must not be nil.
	Tree func() Tree

	// Act does an action: a POST to the target that a resource names in its Actions. body is a JSON object, {} if the request
	// has none, whose parameters Act has to check. An error that is a *Problem is told to the client. Any other is logged, and
	// the client hears of an internal error. Calls come side by side. nil if there are no actions.
	Act func(ctx context.Context, target string, body []byte) error

	// Patch changes a resource that the Tree says is patchable, as Act does an action. body is a JSON object that
	// redfish.ReadPatch accepts, with at least one property. It has to change all or nothing. Calls come one at a time, so that
	// what If-Match was compared with is what is changed. nil if nothing can be changed.
	Patch func(ctx context.Context, path string, body []byte) error

	// Accounts returns who may log in, as it is now. It is called once for a request, so it may read a file that has changed. A
	// session ends when its account goes or gets another password. It must not be nil.
	Accounts func() []Account

	// Clock tells the time of a session. nil is the real clock.
	Clock clock.Clock

	// Log gets the failures of the program's functions. nil to log nothing.
	Log *slog.Logger
}

type server struct {
	config   Config
	log      *slog.Logger
	table    table
	patching sync.Mutex
}

// Handler serves the service at /redfish and below it. It panics if Config.Tree or Config.Accounts is nil.
func Handler(c Config) http.Handler {
	if c.Tree == nil || c.Accounts == nil {
		panic("service: there is no tree or there are no accounts")
	}
	if c.Clock == nil {
		c.Clock = clock.Real()
	}
	s := &server{config: c, log: c.Log, table: table{clock: c.Clock}}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	return s
}

// request is one request, and what it sees.
type request struct {
	*server
	w      http.ResponseWriter
	r      *http.Request
	path   string     // without a slash at its end
	who    *principal // nil for a client that has not logged in
	users  []Account  // as Config.Accounts returned them
	tree   Tree       // taken when it is first needed
	bodies map[string]body
	broken bool // a resource could not be written
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("OData-Version", "4.0")
	w.Header().Set("Cache-Control", "no-cache")
	q := &request{server: s, w: w, r: r, path: strings.TrimSuffix(r.URL.Path, "/")}
	if v := r.Header.Get("OData-Version"); v != "" && v != "4.0" {
		q.fail(problem(http.StatusPreconditionFailed, "HeaderInvalid", "OData-Version"))
		return
	}
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	open := read && redfish.NeedsNoLogin(q.path) ||
		r.Method == http.MethodPost && q.path == sessionsPath
	q.users = s.config.Accounts()
	who, refused := s.table.authenticate(r.Header, q.users)
	if who == nil && !open {
		w.Header().Set("WWW-Authenticate", `Basic realm="Redfish"`)
		q.fail(refused)
		return
	}
	q.who = who
	query, wrong := readQuery(r.URL.RawQuery)
	if !read && (wrong != nil || query.Expand != nil || query.Select != nil) {
		wrong = problem(http.StatusBadRequest, "QueryNotSupportedOnOperation")
	}
	switch {
	case wrong != nil:
		q.fail(wrong)
	case q.path == "/redfish" && read:
		q.send(http.StatusOK, "application/json", []byte(`{"v1":"`+rootPath+`/"}`))
	case q.path == metadataPath && read:
		q.metadata()
	case read:
		q.get(query)
	case r.Method == http.MethodPost && q.path == sessionsPath:
		q.login()
	default:
		q.write()
	}
}

// body is a resource as it is served.
type body struct {
	json  []byte
	allow string // the methods it takes
}

// resource returns the resource at a path. It returns false if there is none.
func (q *request) resource(path string) (body, bool) {
	if b, ok := q.bodies[path]; ok {
		return b, true
	}
	v, allow, ok := q.own(path)
	if !ok {
		return body{}, false
	}
	b, err := json.Marshal(v)
	if err != nil {
		q.log.Error("a resource cannot be written", "path", path, "error", err)
		q.broken = true
		return body{}, false
	}
	if q.bodies == nil {
		q.bodies = map[string]body{}
	}
	q.bodies[path] = body{b, allow}
	return q.bodies[path], true
}

// state is the tree of this request.
func (q *request) state() Tree {
	if q.tree == nil {
		q.tree = q.config.Tree()
	}
	return q.tree
}

func (q *request) get(query redfish.Query) {
	res, ok := q.resource(q.path)
	if !ok {
		if q.offered() {
			q.notAllowed(http.MethodPost)
			return
		}
		q.notFound()
		return
	}
	if !q.mayRead(q.path) {
		q.fail(problem(http.StatusForbidden, "InsufficientPrivilege"))
		return
	}
	q.w.Header().Set("Allow", res.allow)
	if query.Expand == nil && query.Select == nil {
		tag := etag(res.json)
		q.w.Header().Set("ETag", tag)
		if redfish.TagNamed(strings.Join(q.r.Header.Values("If-None-Match"), ","), tag) {
			q.w.WriteHeader(http.StatusNotModified)
			return
		}
		q.send(http.StatusOK, "application/json", res.json)
		return
	}
	out := res.json
	if query.Select != nil {
		out = selected(out, query.Select)
	}
	if query.Expand == nil {
		q.send(http.StatusOK, "application/json", out)
		return
	}
	parts, err := redfish.Inline(out, *query.Expand, func(path string, _ int) ([]byte, int, bool) {
		path = strings.TrimSuffix(path, "/")
		if !q.mayRead(path) {
			return nil, 0, false
		}
		b, ok := q.resource(path)
		return b.json, MaxExpandLevels, ok
	}, redfish.ExpandLimits{Bodies: MaxExpandBodies, Bytes: MaxExpandBytes})
	switch {
	case errors.Is(err, redfish.ErrExpandLimit):
		q.fail(problem(http.StatusInsufficientStorage, "InsufficientStorage"))
	case err != nil:
		q.internal("a resource cannot be expanded", err)
	default:
		q.send(http.StatusOK, "application/json", bytes.Join(parts, nil))
	}
}

// mayRead says whether who asks may see the resource at a path.
func (q *request) mayRead(path string) bool {
	switch {
	case q.who == nil:
		return path == rootPath || path == odataPath
	case strings.HasPrefix(path, accountsPath+"/"):
		return q.who.role == Administrator || path == accountsPath+"/"+q.who.id
	}
	return true
}

// mayChange says whether who asks may send an action or a PATCH to a path. The managers are for an administrator, as DMTF's
// privileges have it.
func (q *request) mayChange(path string) bool {
	managers := rootPath + "/Managers"
	if path == managers || strings.HasPrefix(path, managers+"/") {
		return q.who.role == Administrator
	}
	return q.who.role != ReadOnly
}

// offered says whether the path is the target of an action of a resource above it.
func (q *request) offered() bool {
	at, ok := q.actionOf()
	if !ok {
		return false
	}
	res, ok := q.resource(at)
	var v struct{ Actions any }
	return ok && json.Unmarshal(res.json, &v) == nil && targets(v.Actions, q.path)
}

// actionOf returns the path of the resource whose action the path of the request would be.
func (q *request) actionOf() (string, bool) {
	i := strings.LastIndex(q.path, "/Actions/")
	if i < 0 {
		return "", false
	}
	return q.path[:i], true
}

// targets says whether an action in v has the target.
func targets(v any, target string) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	if m["target"] == target {
		return true
	}
	for _, inner := range m {
		if targets(inner, target) {
			return true
		}
	}
	return false
}

// write answers a method that changes something, other than a login.
func (q *request) write() {
	if q.path == metadataPath || q.path == "/redfish" {
		q.notAllowed(readable)
		return
	}
	res, found := q.resource(q.path)
	if !found {
		at, action := q.actionOf()
		_, there := q.resource(at)
		switch {
		case !action || !there:
			q.notFound()
		case q.r.Method == http.MethodPost:
			q.action(at)
		case q.offered():
			q.notAllowed(http.MethodPost)
		default:
			q.notFound()
		}
		return
	}
	switch {
	case !strings.Contains(", "+res.allow+",", ", "+q.r.Method+","):
		q.notAllowed(res.allow)
	case q.r.Method == http.MethodDelete:
		q.logout()
	case !q.mayChange(q.path):
		q.fail(problem(http.StatusForbidden, "InsufficientPrivilege"))
	default:
		q.patch()
	}
}

// action does the action of the resource at a path.
func (q *request) action(at string) {
	switch {
	case !q.mayChange(at):
		q.fail(problem(http.StatusForbidden, "InsufficientPrivilege"))
		return
	case q.config.Act == nil || !q.offered():
		q.fail(problem(http.StatusBadRequest, "ActionNotSupported", q.path[strings.LastIndexByte(q.path, '/')+1:]))
		return
	}
	sent, _, ok := q.object()
	if !ok {
		return
	}
	if len(sent) == 0 {
		sent = []byte("{}")
	}
	q.done(q.config.Act(q.r.Context(), q.path, sent))
}

func (q *request) patch() {
	// The body is read first, so that a client that is slow to send it holds up nobody.
	sent, properties, ok := q.object()
	switch {
	case !ok:
	case properties == 0:
		q.fail(problem(http.StatusBadRequest, "NoOperation"))
	default:
		switch current, err := q.change(sent); {
		case q.broken:
			q.notFound()
		case !current:
			q.fail(problem(http.StatusPreconditionFailed, "PreconditionFailed"))
		default:
			q.done(err)
		}
	}
}

// change calls Config.Patch, unless If-Match names another state than the resource has now, which current then says. It is one
// at a time, so that nothing is changed between what is compared and what is done. It writes no answer, as a client that is
// slow to take one must not hold up the others.
func (q *request) change(sent []byte) (current bool, err error) {
	q.patching.Lock()
	defer q.patching.Unlock()
	if given := q.r.Header.Values("If-Match"); len(given) > 0 {
		q.tree, q.bodies = nil, nil // as it is now, not as it was when the request came
		res, ok := q.resource(q.path)
		if !ok || !redfish.TagNamed(strings.Join(given, ","), etag(res.json)) {
			return false, nil
		}
	}
	return true, q.config.Patch(q.r.Context(), q.path, sent)
}

// object reads the body of a request, which is empty or a JSON object, and says how many properties it sets. It has answered the
// request if it returns false.
func (q *request) object() ([]byte, int, bool) {
	sent, err := io.ReadAll(http.MaxBytesReader(q.w, q.r.Body, MaxBody))
	var long *http.MaxBytesError
	switch {
	case errors.As(err, &long):
		q.fail(problem(http.StatusRequestEntityTooLarge, "PayloadTooLarge"))
		return nil, 0, false
	case err != nil:
		q.fail(problem(http.StatusBadRequest, "UnrecognizedRequestBody"))
		return nil, 0, false
	case len(sent) > 0 && !json.Valid(sent):
		q.fail(problem(http.StatusBadRequest, "MalformedJSON"))
		return nil, 0, false
	}
	properties, ok := redfish.ReadPatch(sent)
	if !ok || len(sent) > 0 && !jsondoc.IsObject(sent) {
		q.fail(problem(http.StatusBadRequest, "UnrecognizedRequestBody"))
		return nil, 0, false
	}
	return sent, len(properties), true
}

// done answers with what a function of the program returned.
func (q *request) done(err error) {
	var p *Problem
	switch {
	case err == nil:
		q.w.WriteHeader(http.StatusNoContent)
	case errors.As(err, &p):
		q.fail(p)
	default:
		q.internal("a change failed", err)
	}
}

func (q *request) send(status int, contentType string, b []byte) {
	q.w.Header().Set("Content-Type", contentType)
	q.w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	q.w.WriteHeader(status)
	if q.r.Method != http.MethodHead {
		// A client that has gone is no failure. The bytes are JSON or XML that this package encoded.
		_, _ = q.w.Write(b) //nolint:gosec // not HTML
	}
}

// etag is the entity tag of a body, which is strong: it names these bytes.
func etag(b []byte) string {
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}
