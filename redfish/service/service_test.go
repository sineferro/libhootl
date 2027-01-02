// SPDX-License-Identifier: BSD-3-Clause

package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/redfish/dmtf"
	"github.com/sineferro/libhootl/redfish/redfishtest"
	"github.com/sineferro/libhootl/redfish/service"
)

const (
	root       = "/redfish/v1"
	sessions   = root + "/SessionService/Sessions"
	accounts   = root + "/AccountService/Accounts"
	strip      = root + "/PowerEquipment/RackPDUs/1"
	outlet     = strip + "/Outlets/1"
	switching  = outlet + "/Actions/Outlet.PowerControl"
	manager    = root + "/Managers/1"
	resetting  = manager + "/Actions/Manager.Reset"
	adminLogin = "admin:first-secret"
	opsLogin   = "ops:second-secret"
	eyeLogin   = "eye:third-secret"
)

type object = map[string]any

func ref(path string) object { return object{"@odata.id": path} }

// plant is a power strip with one outlet, whose state a test changes between requests.
type plant struct {
	mu       sync.Mutex
	on       bool
	label    string
	trees    int
	accounts []service.Account
	acted    []string
	asked    int
	refuse   error
}

type snapshot map[string]any

func (s snapshot) Resource(path string) (any, bool, bool) {
	v, ok := s[path]
	return v, path == strip, ok
}

func (p *plant) tree() service.Tree {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.trees++
	state := "Off"
	if p.on {
		state = "On"
	}
	made := func(path, typ, name string, more object) object {
		more["@odata.id"], more["@odata.type"], more["Name"] = path, typ, name
		return more
	}
	list := func(path, typ string, members ...string) object {
		refs := []any{}
		for _, m := range members {
			refs = append(refs, ref(m))
		}
		return made(path, "#"+typ+"."+typ, typ, object{"Members": refs, "Members@odata.count": len(refs)})
	}
	equipment := root + "/PowerEquipment"
	return snapshot{
		root: object{"@odata.id": root + "/", "Product": "Strip", "PowerEquipment": ref(equipment),
			"Managers": ref(root + "/Managers")},
		equipment: made(equipment, "#PowerEquipment.v1_2_0.PowerEquipment", "Power", object{"Id": "PowerEquipment",
			"RackPDUs": ref(equipment + "/RackPDUs")}),
		equipment + "/RackPDUs": list(equipment+"/RackPDUs", "PowerDistributionCollection", strip),
		strip: made(strip, "#PowerDistribution.v1_4_0.PowerDistribution", "Strip", object{"Id": "1",
			"EquipmentType": "RackPDU", "UserLabel": p.label, "Outlets": ref(strip + "/Outlets"),
			"Status": object{"Health": "OK", "State": "Enabled"}}),
		strip + "/Outlets": list(strip+"/Outlets", "OutletCollection", outlet),
		outlet: made(outlet, "#Outlet.v1_4_0.Outlet", "Outlet 1", object{"Id": "1", "PowerState": state,
			"PowerWatts": object{"Reading": 12.5},
			"Actions":    object{"#Outlet.PowerControl": object{"target": switching}},
			"Links":      object{"BranchCircuit": ref(strip + "/Branches/1")}}),
		strip + "/Branches/1": made(strip+"/Branches/1", "#Circuit.v1_7_0.Circuit", "Bank", object{"Id": "1",
			"Links": object{"Outlets": []any{ref(outlet)}}}),
		root + "/Managers": list(root+"/Managers", "ManagerCollection", manager),
		manager: made(manager, "#Manager.v1_19_0.Manager", "Controller", object{"Id": "1", "ManagerType": "Service",
			"Actions": object{"#Manager.Reset": object{"target": resetting}}}),
	}
}

func (p *plant) users() []service.Account {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked++
	return slices.Clone(p.accounts)
}

func (p *plant) act(_ context.Context, target string, body []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.refuse != nil {
		return p.refuse
	}
	p.acted = append(p.acted, target+" "+string(body))
	p.on = !p.on
	return nil
}

func (p *plant) patch(ctx context.Context, path string, body []byte) error {
	return p.act(ctx, path, body)
}

type rig struct {
	t *testing.T
	p *plant
	c *clock.Driven
	h http.Handler
}

func newRig(t *testing.T, change ...func(*service.Config)) *rig {
	p := &plant{accounts: []service.Account{
		{Name: "admin", Password: "first-secret", Role: service.Administrator},
		{Name: "ops", Password: "second-secret", Role: service.Operator},
		{Name: "eye", Password: "third-secret", Role: service.ReadOnly},
		{Name: "none", Password: "", Role: service.Administrator},
		{Name: "odd", Password: "odd-secret", Role: "Root"},
	}}
	c := clock.NewDriven(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	config := service.Config{Tree: p.tree, Act: p.act, Patch: p.patch, Accounts: p.users, Clock: c}
	for _, f := range change {
		f(&config)
	}
	return &rig{t, p, c, service.Handler(config)}
}

type answer struct {
	status int
	head   http.Header
	raw    []byte
	body   object
}

// send asks with a login of the form name:password, a token, or neither. more are names and values of headers.
func (r *rig) send(method, target, as, body string, more ...string) answer {
	r.t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if name, password, basic := strings.Cut(as, ":"); basic {
		req.SetBasicAuth(name, password)
	} else if as != "" {
		req.Header.Set("X-Auth-Token", as)
	}
	for i := 0; i+1 < len(more); i += 2 {
		req.Header.Add(more[i], more[i+1])
	}
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, req)
	a := answer{status: w.Code, head: w.Header(), raw: w.Body.Bytes()}
	if a.head.Get("OData-Version") != "4.0" {
		r.t.Errorf("%s %s: no OData-Version", method, target)
	}
	if strings.HasPrefix(a.head.Get("Content-Type"), "application/json") && method != http.MethodHead {
		if err := json.Unmarshal(a.raw, &a.body); err != nil {
			r.t.Errorf("%s %s: %v: %s", method, target, err, a.raw)
		}
		r.check(method+" "+target, a)
	}
	return a
}

// check holds every body to DMTF: an error is a message of Base, and a resource has what its schema has.
func (r *rig) check(what string, a answer) {
	r.t.Helper()
	e, failed := a.body["error"].(object)
	if !failed {
		if a.body["v1"] == nil && a.body["value"] == nil {
			if u := redfishtest.Unknown(a.raw); u != nil {
				r.t.Errorf("%s: the schema does not have %q", what, u)
			}
		}
		return
	}
	info := e["@Message.ExtendedInfo"].([]any)[0].(object)
	id, prefixed := strings.CutPrefix(info["MessageId"].(string), dmtf.BaseRegistry+".")
	m, known := dmtf.BaseMessage(id)
	var args []string
	for _, v := range info["MessageArgs"].([]any) {
		args = append(args, v.(string))
	}
	text := m.Fill(args...)
	if !prefixed || !known || info["Message"] != text || strings.Contains(text, "%") || e["message"] != text ||
		e["code"] != info["MessageId"] || info["MessageSeverity"] != m.Severity || info["Resolution"] != m.Resolution {
		r.t.Errorf("%s: not a message of Base: %s", what, a.raw)
	}
}

// message is the name of the Base message of an error, or "".
func (a answer) message() string {
	e, _ := a.body["error"].(object)
	code, _ := e["code"].(string)
	return code[strings.LastIndexByte(code, '.')+1:]
}

func (r *rig) want(a answer, status int, message string) {
	r.t.Helper()
	if a.status != status || a.message() != message {
		r.t.Errorf("%d %q, want %d %q: %s", a.status, a.message(), status, message, a.raw)
	}
}

func (r *rig) login(login string) (token, session string) {
	r.t.Helper()
	name, password, _ := strings.Cut(login, ":")
	a := r.send("POST", sessions, "", fmt.Sprintf(`{"UserName":%q,"Password":%q}`, name, password))
	if a.status != http.StatusCreated || a.head.Get("X-Auth-Token") == "" || a.head.Get("Location") != a.body["@odata.id"] ||
		a.body["UserName"] != name || a.body["Password"] != nil {
		r.t.Fatalf("login: %d %v %s", a.status, a.head, a.raw)
	}
	return a.head.Get("X-Auth-Token"), a.head.Get("Location")
}

func TestUnauthenticated(t *testing.T) {
	r := newRig(t)
	if a := r.send("GET", "/redfish", "", ""); a.status != 200 || a.body["v1"] != root+"/" {
		t.Errorf("versions: %s", a.raw)
	}
	a := r.send("GET", root, "", "")
	slash := r.send("GET", root+"/", "", "")
	if a.status != 200 || !bytes.Equal(a.raw, slash.raw) {
		t.Errorf("the root with and without a slash: %s / %s", a.raw, slash.raw)
	}
	var top struct {
		ID             string `json:"@odata.id"`
		Product, Id    string
		RedfishVersion string
		Links          struct {
			Sessions struct {
				ID string `json:"@odata.id"`
			}
		}
		SessionService, AccountService, PowerEquipment object
		ProtocolFeaturesSupported                      struct {
			SelectQuery, FilterQuery, OnlyMemberQuery bool
			ExpandQuery                               struct {
				ExpandAll, Levels, Links, NoLinks bool
				MaxLevels                         int
			}
		}
	}
	err := json.Unmarshal(a.raw, &top)
	if err != nil || top.ID != root+"/" || top.Product != "Strip" || top.Id != "RootService" ||
		top.RedfishVersion == "" || top.Links.Sessions.ID != sessions || top.SessionService == nil || top.AccountService == nil ||
		top.PowerEquipment == nil {
		t.Errorf("the root: %v %s", err, a.raw)
	}
	f := top.ProtocolFeaturesSupported
	if !f.SelectQuery || f.FilterQuery || f.OnlyMemberQuery || !f.ExpandQuery.ExpandAll || !f.ExpandQuery.Levels ||
		!f.ExpandQuery.Links || !f.ExpandQuery.NoLinks || f.ExpandQuery.MaxLevels != service.MaxExpandLevels {
		t.Errorf("what the root says it supports: %+v", f)
	}
	odata := r.send("GET", root+"/odata", "", "")
	urls := map[any]bool{}
	for _, v := range odata.body["value"].([]any) {
		urls[v.(object)["url"]] = true
	}
	for _, u := range []string{root + "/", root + "/SessionService", root + "/AccountService", root + "/PowerEquipment",
		root + "/Managers"} {
		if !urls[u] {
			t.Errorf("odata has no %s: %s", u, odata.raw)
		}
	}
	m := r.send("GET", root+"/$metadata", "", "")
	if m.status != 200 || !strings.HasPrefix(m.head.Get("Content-Type"), "application/xml") {
		t.Fatalf("metadata: %d %v", m.status, m.head)
	}
	for _, ns := range []string{"ServiceRoot", "Outlet.v1_4_0", "OutletCollection", "Circuit", "Session",
		"ManagerAccount", "Role"} {
		if !bytes.Contains(m.raw, []byte(`Namespace="`+ns)) {
			t.Errorf("metadata has no %s: %s", ns, m.raw)
		}
	}
	// What a client that has not logged in may not see, it may not even learn to be missing.
	for _, path := range []string{strip, root + "/Nothing", root + "/SessionService", sessions, accounts} {
		a := r.send("GET", path, "", "")
		r.want(a, 401, "NoValidSession")
		if a.head.Get("WWW-Authenticate") != `Basic realm="Redfish"` {
			t.Errorf("no challenge: %v", a.head)
		}
	}
	if a := r.send("GET", root+"?$expand=*", "", ""); bytes.Contains(a.raw, []byte("ManagerCollection")) {
		t.Errorf("$expand shows what needs a login: %s", a.raw)
	}
}

func TestBasic(t *testing.T) {
	r := newRig(t)
	r.want(r.send("GET", strip, eyeLogin, ""), 200, "")
	for _, login := range []string{"eye:first-secret", "Eye:third-secret", "nobody:third-secret", "eye:", "none:",
		"odd:odd-secret"} {
		r.want(r.send("GET", strip, login, ""), 401, "AccessUnauthorized")
	}
	token, _ := r.login(eyeLogin)
	// One way of logging in, once.
	r.want(r.send("GET", strip, eyeLogin, "", "X-Auth-Token", token), 401, "AccessUnauthorized")
	r.want(r.send("GET", strip, token, "", "X-Auth-Token", token), 401, "AccessUnauthorized")
	r.want(r.send("GET", strip, "", "", "Authorization", "Bearer x"), 401, "AccessUnauthorized")
}

func TestSessions(t *testing.T) {
	r := newRig(t)
	token, session := r.login(opsLogin)
	r.want(r.send("GET", strip, token, ""), 200, "")
	list := r.send("GET", sessions, token, "")
	if list.body["Members@odata.count"] != 1.0 || list.body["Members"].([]any)[0].(object)["@odata.id"] != session {
		t.Errorf("sessions: %s", list.raw)
	}
	if a := r.send("GET", session, token, ""); a.body["UserName"] != "ops" {
		t.Errorf("the session: %s", a.raw)
	}
	if a := r.send("GET", root+"/SessionService", token, ""); a.body["SessionTimeout"] != service.SessionTimeout.Seconds() {
		t.Errorf("the service: %s", a.raw)
	}
	if a := r.send("DELETE", session, token, ""); a.status != 204 {
		t.Errorf("logout: %d %s", a.status, a.raw)
	}
	r.want(r.send("GET", strip, token, ""), 401, "NoValidSession")
	r.want(r.send("DELETE", session, adminLogin, ""), 404, "ResourceNotFound")

	r.want(r.send("POST", sessions, "", `{"UserName":"ops","Password":"first-secret"}`), 401, "AccessUnauthorized")
	r.want(r.send("POST", sessions, "", `{"UserName":"ops"}`), 400, "PropertyMissing")
	r.want(r.send("POST", sessions, "", `{"Password":"x"}`), 400, "PropertyMissing")
	r.want(r.send("POST", sessions, "", `{"UserName":"ops",`), 400, "MalformedJSON")
	r.want(r.send("POST", sessions, "", `{"UserName":"ops","UserName":"eye","Password":"x"}`), 400, "UnrecognizedRequestBody")
	r.want(r.send("POST", sessions, "", `{"UserName":1,"Password":"x"}`), 400, "PropertyValueTypeError")
}

func TestSessionsEnd(t *testing.T) {
	r := newRig(t)
	token, _ := r.login(opsLogin)
	idle, _ := r.login(eyeLogin)
	r.c.Advance(service.SessionTimeout - time.Second)
	r.want(r.send("GET", strip, token, ""), 200, "") // use starts the time again
	r.c.Advance(time.Second)
	r.want(r.send("GET", strip, idle, ""), 401, "NoValidSession")
	r.c.Advance(service.SessionTimeout - 2*time.Second)
	r.want(r.send("GET", strip, token, ""), 200, "")

	r.p.mu.Lock()
	r.p.accounts[1].Password = "changed"
	r.p.mu.Unlock()
	r.want(r.send("GET", strip, token, ""), 401, "NoValidSession")

	eye, _ := r.login(eyeLogin)
	r.p.mu.Lock()
	r.p.accounts = r.p.accounts[:1]
	r.p.mu.Unlock()
	r.want(r.send("GET", strip, eye, ""), 401, "NoValidSession")
}

func TestSessionLimit(t *testing.T) {
	r := newRig(t)
	for range service.MaxSessions {
		r.login(eyeLogin)
	}
	r.want(r.send("POST", sessions, "", `{"UserName":"eye","Password":"third-secret"}`), 503, "SessionLimitExceeded")
	r.c.Advance(service.SessionTimeout)
	r.login(eyeLogin)
}

func TestRoles(t *testing.T) {
	r := newRig(t)
	r.want(r.send("POST", switching, eyeLogin, ""), 403, "InsufficientPrivilege")
	r.want(r.send("PATCH", strip, eyeLogin, `{"UserLabel":"x"}`), 403, "InsufficientPrivilege")
	r.want(r.send("POST", resetting, opsLogin, ""), 403, "InsufficientPrivilege")
	if len(r.p.acted) != 0 {
		t.Fatalf("what was refused was done: %q", r.p.acted)
	}
	r.want(r.send("POST", switching, opsLogin, ""), 204, "")
	r.want(r.send("PATCH", strip, opsLogin, `{"UserLabel":"x"}`), 204, "")
	r.want(r.send("POST", resetting, adminLogin, ""), 204, "")

	// An account is for its owner and for an administrator.
	list := r.send("GET", accounts+"?$expand=.", opsLogin, "")
	members := list.body["Members"].([]any)
	if len(members) != 5 {
		t.Fatalf("accounts: %s", list.raw)
	}
	var seen []any
	var others string
	for _, m := range members {
		if name, ok := m.(object)["UserName"]; ok {
			seen = append(seen, name)
		} else {
			others, _ = m.(object)["@odata.id"].(string)
		}
	}
	if !slices.Equal(seen, []any{"ops"}) {
		t.Errorf("an operator sees the accounts %v", seen)
	}
	r.want(r.send("GET", others, opsLogin, ""), 403, "InsufficientPrivilege")
	all := r.send("GET", accounts+"?$expand=.", adminLogin, "")
	first := all.body["Members"].([]any)[2].(object)
	if first["UserName"] != "eye" || first["RoleId"] != "ReadOnly" || first["Password"] != nil {
		t.Errorf("an account: %s", all.raw)
	}
	if bytes.Contains(all.raw, []byte("secret")) {
		t.Errorf("a password is served: %s", all.raw)
	}
	for _, role := range []string{"Administrator", "Operator", "ReadOnly"} {
		a := r.send("GET", root+"/AccountService/Roles/"+role, eyeLogin, "")
		privileges, _ := a.body["AssignedPrivileges"].([]any)
		if a.body["RoleId"] != role || slices.Contains(privileges, any("ConfigureComponents")) != (role != "ReadOnly") ||
			slices.Contains(privileges, any("ConfigureUsers")) != (role == "Administrator") {
			t.Errorf("role %s: %s", role, a.raw)
		}
	}
	for _, path := range []string{root + "/AccountService", root + "/AccountService/Roles"} {
		r.want(r.send("GET", path, eyeLogin, ""), 200, "")
	}

	// Another's session is for an administrator to end.
	_, theirs := r.login(eyeLogin)
	r.want(r.send("DELETE", theirs, opsLogin, ""), 403, "InsufficientPrivilege")
	r.want(r.send("DELETE", theirs, adminLogin, ""), 204, "")
}

func TestMethods(t *testing.T) {
	r := newRig(t)
	get := r.send("GET", outlet, eyeLogin, "")
	head := r.send("HEAD", outlet, eyeLogin, "")
	if get.head.Get("Allow") != "GET, HEAD" || head.status != 200 || len(head.raw) != 0 ||
		head.head.Get("ETag") != get.head.Get("ETag") || head.head.Get("Content-Length") != fmt.Sprint(len(get.raw)) {
		t.Errorf("HEAD: %d %v", head.status, head.head)
	}
	_, session := r.login(adminLogin)
	for _, c := range []struct{ method, path, allow string }{
		{"PUT", outlet, "GET, HEAD"},
		{"DELETE", outlet, "GET, HEAD"},
		{"POST", outlet, "GET, HEAD"},
		{"PATCH", outlet, "GET, HEAD"},
		{"DELETE", strip, "GET, HEAD, PATCH"},
		{"GET", switching, "POST"},
		{"PATCH", sessions, "GET, HEAD, POST"},
		{"PATCH", session, "GET, HEAD, DELETE"},
		{"PATCH", accounts + "/1", "GET, HEAD"},
		{"POST", accounts, "GET, HEAD"},
		{"DELETE", root + "/SessionService", "GET, HEAD"},
		{"POST", root + "/$metadata", "GET, HEAD"},
	} {
		a := r.send(c.method, c.path, adminLogin, "{}")
		r.want(a, 405, "OperationNotAllowed")
		if a.head.Get("Allow") != c.allow {
			t.Errorf("%s %s: Allow %q, want %q", c.method, c.path, a.head.Get("Allow"), c.allow)
		}
	}
	r.want(r.send("GET", strip+"/Outlets/9", eyeLogin, ""), 404, "ResourceNotFound")
	r.want(r.send("DELETE", strip+"/Outlets/9", adminLogin, ""), 404, "ResourceNotFound")
	r.want(r.send("GET", outlet+"//", eyeLogin, ""), 404, "ResourceNotFound")
	r.want(r.send("GET", outlet, eyeLogin, "", "OData-Version", "3.0"), 412, "HeaderInvalid")
	r.want(r.send("GET", outlet, eyeLogin, "", "OData-Version", "4.0"), 200, "")
}

func TestActions(t *testing.T) {
	r := newRig(t)
	body := `{"PowerState":"On"}`
	r.want(r.send("POST", switching, opsLogin, body), 204, "")
	r.want(r.send("POST", switching+"/", opsLogin, ""), 204, "")
	if !slices.Equal(r.p.acted, []string{switching + " " + body, switching + " {}"}) {
		t.Errorf("acted: %q", r.p.acted)
	}
	r.want(r.send("POST", outlet+"/Actions/Outlet.ResetMetrics", opsLogin, ""), 400, "ActionNotSupported")
	r.want(r.send("POST", strip+"/Outlets/9/Actions/Outlet.PowerControl", opsLogin, ""), 404, "ResourceNotFound")
	r.want(r.send("POST", switching, opsLogin, `{"PowerState":`), 400, "MalformedJSON")
	r.want(r.send("POST", switching, opsLogin, `[]`), 400, "UnrecognizedRequestBody")
	r.want(r.send("POST", switching, opsLogin, `{"a":1,"a":2}`), 400, "UnrecognizedRequestBody")
	r.want(r.send("POST", switching, opsLogin, `{"a":"`+strings.Repeat("x", service.MaxBody)+`"}`), 413, "PayloadTooLarge")

	r.p.refuse = &service.Problem{ID: "ActionParameterValueNotInList", Args: []string{"Dim", "PowerState", "PowerControl"}}
	r.want(r.send("POST", switching, opsLogin, body), 400, "ActionParameterValueNotInList")
	r.p.refuse = fmt.Errorf("wrapped: %w", &service.Problem{Status: 409, ID: "ResourceInUse"})
	r.want(r.send("POST", switching, opsLogin, body), 409, "ResourceInUse")

	var log bytes.Buffer
	r = newRig(t, func(c *service.Config) { c.Log = slog.New(slog.NewTextHandler(&log, nil)) })
	for _, err := range []error{errors.New("the wire is cut"), &service.Problem{ID: "NoSuchMessage"}} {
		r.p.refuse = err
		a := r.send("POST", switching, opsLogin, body)
		r.want(a, 500, "InternalError")
		if bytes.Contains(a.raw, []byte("wire")) {
			t.Errorf("the client is told what went wrong inside: %s", a.raw)
		}
	}
	if !strings.Contains(log.String(), "the wire is cut") || !strings.Contains(log.String(), "NoSuchMessage") {
		t.Errorf("the log: %s", &log)
	}

	r = newRig(t, func(c *service.Config) { c.Act, c.Patch = nil, nil })
	r.want(r.send("POST", switching, opsLogin, body), 400, "ActionNotSupported")
	a := r.send("PATCH", strip, opsLogin, `{"UserLabel":"x"}`)
	r.want(a, 405, "OperationNotAllowed")
	if a.head.Get("Allow") != "GET, HEAD" {
		t.Errorf("Allow %q with no Patch", a.head.Get("Allow"))
	}
}

func TestPatchAndETag(t *testing.T) {
	r := newRig(t)
	first := r.send("GET", strip, eyeLogin, "")
	tag := first.head.Get("ETag")
	if len(tag) < 10 || tag[0] != '"' {
		t.Fatalf("ETag %q", tag)
	}
	for _, match := range []string{tag, `"other", ` + tag, "*"} {
		a := r.send("GET", strip, eyeLogin, "", "If-None-Match", match)
		if a.status != 304 || len(a.raw) != 0 || a.head.Get("ETag") != tag {
			t.Errorf("If-None-Match %s: %d %v", match, a.status, a.head)
		}
	}
	r.want(r.send("GET", strip, eyeLogin, "", "If-None-Match", `"other"`), 200, "")
	r.p.label = "changed"
	second := r.send("GET", strip, eyeLogin, "", "If-None-Match", tag)
	if second.status != 200 || second.head.Get("ETag") == tag || second.body["UserLabel"] != "changed" {
		t.Errorf("after a change: %d %v %s", second.status, second.head, second.raw)
	}
	for _, query := range []string{"?$select=Name", "?$expand=."} {
		if a := r.send("GET", strip+query, eyeLogin, ""); a.head.Get("ETag") != "" {
			t.Errorf("%s has an ETag, which names no resource", query)
		}
	}

	r.want(r.send("PATCH", strip, opsLogin, `{"UserLabel":"x"}`, "If-Match", tag), 412, "PreconditionFailed")
	r.want(r.send("PATCH", strip, opsLogin, `{"UserLabel":"x"}`, "If-Match", "W/"+second.head.Get("ETag")), 204, "")
	r.want(r.send("PATCH", strip, opsLogin, `{}`), 400, "NoOperation")
	r.want(r.send("PATCH", strip, opsLogin, ``), 400, "NoOperation")
	r.want(r.send("PATCH", strip, opsLogin, `{"UserLabel"`), 400, "MalformedJSON")
	if !slices.Equal(r.p.acted, []string{strip + ` {"UserLabel":"x"}`}) {
		t.Errorf("patched: %q", r.p.acted)
	}
	r.p.refuse = &service.Problem{ID: "PropertyNotWritable", Args: []string{"Name"}}
	r.want(r.send("PATCH", strip, opsLogin, `{"Name":"x"}`), 400, "PropertyNotWritable")
}

// ended is a body that says when it has been read to its end.
type ended struct {
	io.Reader
	read func()
}

func (e ended) Read(b []byte) (int, error) {
	n, err := e.Reader.Read(b)
	if err == io.EOF {
		e.read()
	}
	return n, err
}

// Of two changes that name the same state, one is refused: it would be made to what its client has not seen.
func TestPatchSideBySide(t *testing.T) {
	entered, release := make(chan struct{}, 2), make(chan struct{})
	var r *rig
	r = newRig(t, func(c *service.Config) {
		c.Patch = func(context.Context, string, []byte) error {
			entered <- struct{}{}
			<-release
			r.p.mu.Lock()
			defer r.p.mu.Unlock()
			r.p.label += "+"
			return nil
		}
	})
	tag := r.send("GET", strip, eyeLogin, "").head.Get("ETag")
	read := make(chan struct{})
	patch := func(body io.Reader) <-chan int {
		status := make(chan int, 1)
		req := httptest.NewRequest("PATCH", strip, body)
		req.SetBasicAuth("ops", "second-secret")
		req.Header.Set("If-Match", tag)
		go func() {
			w := httptest.NewRecorder()
			r.h.ServeHTTP(w, req)
			status <- w.Code
		}()
		return status
	}
	first := patch(strings.NewReader(`{"UserLabel":"one"}`))
	<-entered
	var once sync.Once
	second := patch(ended{strings.NewReader(`{"UserLabel":"two"}`), func() { once.Do(func() { close(read) }) }})
	<-read
	close(release)
	if a, b := <-first, <-second; a != 204 || b != 412 {
		t.Errorf("the changes were answered with %d and %d, want 204 and 412", a, b)
	}
}

func TestExpand(t *testing.T) {
	r := newRig(t)
	state := func(a answer) any {
		outlets, _ := a.body["Outlets"].(object)
		members, _ := outlets["Members"].([]any)
		if len(members) == 0 {
			return nil
		}
		return members[0].(object)["PowerState"]
	}
	trees := r.p.trees
	a := r.send("GET", strip+"?$expand=.($levels=2)", eyeLogin, "")
	if state(a) != "Off" || r.p.trees != trees+1 {
		t.Errorf("two levels from %d trees: %s", r.p.trees-trees, a.raw)
	}
	one := r.send("GET", strip+"?$expand=.", eyeLogin, "")
	if state(one) != nil || !bytes.Contains(one.raw, []byte("OutletCollection")) {
		t.Errorf("one level: %s", one.raw)
	}
	links := r.send("GET", outlet+"?$expand=~", eyeLogin, "")
	if !bytes.Contains(links.raw, []byte("#Circuit.")) {
		t.Errorf("links: %s", links.raw)
	}
	if a := r.send("GET", outlet+"?$expand=.", eyeLogin, ""); bytes.Contains(a.raw, []byte("#Circuit.")) {
		t.Errorf("all but links: %s", a.raw)
	}
	asked := r.p.asked
	all := r.send("GET", root+"?$expand=*($levels=6)", adminLogin, "")
	if r.p.asked != asked+1 {
		t.Errorf("the accounts were asked for %d times", r.p.asked-asked)
	}
	if !bytes.Contains(all.raw, []byte("#Outlet.")) || !bytes.Contains(all.raw, []byte("#ManagerAccountCollection.")) {
		t.Errorf("all from the root: %s", all.raw)
	}
	r.want(r.send("GET", strip+"?$expand=.($levels=7)", eyeLogin, ""), 400, "QueryParameterOutOfRange")
	r.want(r.send("GET", strip+"?$expand=x", eyeLogin, ""), 400, "QueryParameterValueError")
}

// A program's fault is not a resource that is missing.
func TestBrokenTree(t *testing.T) {
	for path, broken := range map[string]snapshot{
		strip: {strip: object{"Name": make(chan int)}},
		root:  {root: []any{}},
	} {
		r := newRig(t, func(c *service.Config) { c.Tree = func() service.Tree { return broken } })
		r.want(r.send("GET", path, eyeLogin, ""), 500, "InternalError")
	}
	for _, without := range []service.Config{{Tree: (&plant{}).tree}, {Accounts: (&plant{}).users}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("a service without a tree or accounts")
				}
			}()
			service.Handler(without)
		}()
	}
}

// An $expand is bounded by what it asks for and by what it gives.
func TestExpandBounds(t *testing.T) {
	list := root + "/List"
	for _, c := range []struct{ members, size int }{{service.MaxExpandBodies + 1, 1}, {600, 8 << 10}} {
		members := make([]any, c.members)
		tree := snapshot{list: object{"@odata.id": list, "Members": members}}
		for i := range members {
			path := fmt.Sprintf("%s/%d", list, i)
			members[i], tree[path] = ref(path), object{"Name": strings.Repeat("x", c.size)}
		}
		r := newRig(t, func(config *service.Config) { config.Tree = func() service.Tree { return tree } })
		req := httptest.NewRequest("GET", list+"?$expand=.", nil)
		req.SetBasicAuth("eye", "third-secret")
		w := httptest.NewRecorder()
		r.h.ServeHTTP(w, req)
		if w.Code != 507 || !strings.Contains(w.Body.String(), "InsufficientStorage") {
			t.Errorf("%d members of %d bytes: %d", c.members, c.size, w.Code)
		}
	}
}

func TestSelect(t *testing.T) {
	r := newRig(t)
	for _, c := range []struct{ path, want string }{
		{outlet + "?$select=PowerState",
			`{"@odata.id":"` + outlet + `","@odata.type":"#Outlet.v1_4_0.Outlet","PowerState":"Off"}`},
		{strip + "?$select=Status/Health,Nothing,Name/Inside",
			`{"@odata.id":"` + strip + `","@odata.type":"#PowerDistribution.v1_4_0.PowerDistribution",` +
				`"Name":"Strip","Status":{"Health":"OK"}}`},
		{strip + "/Outlets?$select=Members", `{"@odata.id":"` + strip + `/Outlets","@odata.type":` +
			`"#OutletCollection.OutletCollection","Members":[{"@odata.id":"` + outlet + `"}],"Members@odata.count":1}`},
		{strip + "/Branches/1?$select=Links/Outlets/Nothing", `{"@odata.id":"` + strip + `/Branches/1","@odata.type":` +
			`"#Circuit.v1_7_0.Circuit","Links":{"Outlets":[{"@odata.id":"` + outlet + `"}]}}`},
		{outlet + "?$select=PowerWatts,PowerWatts/Reading", `{"@odata.id":"` + outlet +
			`","@odata.type":"#Outlet.v1_4_0.Outlet","PowerWatts":{"Reading":12.5}}`},
	} {
		if a := r.send("GET", c.path, eyeLogin, ""); a.status != 200 || string(a.raw) != c.want {
			t.Errorf("%s: %d %s\nwant %s", c.path, a.status, a.raw, c.want)
		}
	}
	a := r.send("GET", strip+"?$select=Outlets&$expand=.", eyeLogin, "")
	if !bytes.Contains(a.raw, []byte("#OutletCollection.")) || a.body["Status"] != nil {
		t.Errorf("$select with $expand: %s", a.raw)
	}
}

func TestQuery(t *testing.T) {
	r := newRig(t)
	for _, c := range []struct {
		query, message string
		status         int
	}{
		{"$filter=x", "QueryParameterUnsupported", 501},
		{"$top=1", "QueryParameterUnsupported", 501},
		{"$skip=1", "QueryParameterUnsupported", 501},
		{"$expand=.&$top=1", "QueryParameterUnsupported", 501},
		{"$select=", "QueryParameterValueError", 400},
		{"$expand=.&$expand=.", "QueryCombinationInvalid", 400},
		{"x=%zz", "QueryParameterValueError", 400},
		{"excerpt", "", 200},
		{"vendor=1&only", "", 200},
	} {
		a := r.send("GET", strip+"/Outlets?"+c.query, eyeLogin, "")
		r.want(a, c.status, c.message)
	}
	r.want(r.send("POST", switching+"?$expand=.", opsLogin, ""), 400, "QueryNotSupportedOnOperation")
	r.want(r.send("POST", switching+"?x=1", opsLogin, ""), 204, "")
}

func TestNoSecretsAreTold(t *testing.T) {
	var log bytes.Buffer
	var config service.Config
	r := newRig(t, func(c *service.Config) {
		c.Log = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
		config = *c
	})
	token, _ := r.login(adminLogin)
	r.p.refuse = errors.New("broken")
	r.send("POST", switching, token, "")
	account := config.Accounts()[0]
	told := log.String() + fmt.Sprintf("%v %+v %s %#v", account, account, account, config.Accounts())
	config.Log.Info("x", "account", account)
	told += log.String()
	for _, secret := range []string{"first-secret", token} {
		if strings.Contains(told, secret) {
			t.Errorf("%q is told: %s", secret, told)
		}
	}
	if account.String() != "admin (Administrator)" {
		t.Error(account.String())
	}
}

// Requests come side by side, and the handler holds its sessions together.
func TestSideBySide(t *testing.T) {
	r := newRig(t)
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			token, session := r.login(adminLogin)
			r.send("GET", sessions+"?$expand=.", token, "")
			r.send("POST", switching, token, "")
			r.send("DELETE", session, token, "")
		})
	}
	all.Wait()
}
