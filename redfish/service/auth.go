// SPDX-License-Identifier: BSD-3-Clause

package service

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/sineferro/libhootl/clock"
)

// Role is what an account may do. The three are those that every Redfish service has.
type Role string

// The roles. An Operator may do actions and change resources, but not those of the managers. ReadOnly may only read.
const (
	Administrator Role = "Administrator"
	Operator      Role = "Operator"
	ReadOnly      Role = "ReadOnly"
)

// Account is one who may log in. An account without a password, or with another role than the three, cannot.
type Account struct {
	Name, Password string
	Role           Role
}

// String leaves the password out, and so does GoString.
func (a Account) String() string { return a.Name + " (" + string(a.Role) + ")" }

// GoString is String.
func (a Account) GoString() string { return a.String() }

// principal is who has logged in. id is that of the account's resource.
type principal struct {
	id, name string
	role     Role
}

type session struct {
	id, name        string
	token, password [sha256.Size]byte // digests
	last            time.Time
}

// table has the sessions.
type table struct {
	clock clock.Clock

	mu       sync.Mutex
	made     int
	sessions []*session
}

// find returns the account that has the name and passes. It looks at all, so that its time does not tell which names there are.
func find(accounts []Account, name string, passes func(Account) bool) *principal {
	want := sha256.Sum256([]byte(name))
	var found *principal
	for i, a := range accounts {
		one := sha256.Sum256([]byte(a.Name))
		if subtle.ConstantTimeCompare(want[:], one[:]) == 1 && passes(a) && a.Password != "" &&
			(a.Role == Administrator || a.Role == Operator || a.Role == ReadOnly) {
			found = &principal{strconv.Itoa(i + 1), a.Name, a.Role}
		}
	}
	return found
}

func hasPassword(digest [sha256.Size]byte) func(Account) bool {
	return func(a Account) bool {
		its := sha256.Sum256([]byte(a.Password))
		return subtle.ConstantTimeCompare(digest[:], its[:]) == 1
	}
}

// authenticate returns who the headers of a request name, or why they name nobody.
func (t *table) authenticate(h http.Header, accounts []Account) (*principal, *Problem) {
	authorizations, tokens := h.Values("Authorization"), h.Values("X-Auth-Token")
	wrong := problem(http.StatusUnauthorized, "AccessUnauthorized")
	switch {
	case len(authorizations)+len(tokens) == 0:
		return nil, problem(http.StatusUnauthorized, "NoValidSession")
	case len(authorizations)+len(tokens) > 1:
		return nil, wrong
	case len(authorizations) == 1:
		name, password, ok := (&http.Request{Header: h}).BasicAuth()
		if who := find(accounts, name, hasPassword(sha256.Sum256([]byte(password)))); ok && who != nil {
			return who, nil
		}
		return nil, wrong
	}
	given := sha256.Sum256([]byte(tokens[0]))
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.expire(accounts)
	var one *session
	for _, s := range t.sessions {
		if subtle.ConstantTimeCompare(given[:], s.token[:]) == 1 {
			one = s
		}
	}
	if one == nil {
		return nil, problem(http.StatusUnauthorized, "NoValidSession")
	}
	one.last = now
	return find(accounts, one.name, hasPassword(one.password)), nil
}

// expire ends the sessions that were not used for too long, and those whose account has gone or changed its password. It returns
// the time. It requires t.mu held.
func (t *table) expire(accounts []Account) time.Time {
	now := t.clock.Now()
	t.sessions = slices.DeleteFunc(t.sessions, func(s *session) bool {
		return now.Sub(s.last) >= SessionTimeout || find(accounts, s.name, hasPassword(s.password)) == nil
	})
	return now
}

// add makes a session, and returns its id and token. It returns false if there is no room.
func (t *table) add(name, password string, accounts []Account) (id, token string, ok bool) {
	token = rand.Text()
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.expire(accounts)
	if len(t.sessions) >= MaxSessions {
		return "", "", false
	}
	t.made++
	id = strconv.Itoa(t.made)
	t.sessions = append(t.sessions, &session{id: id, name: name, token: sha256.Sum256([]byte(token)),
		password: sha256.Sum256([]byte(password)), last: now})
	return id, token, true
}

// list returns the ids of the sessions.
func (t *table) list(accounts []Account) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.expire(accounts)
	var ids []string
	for _, s := range t.sessions {
		ids = append(ids, s.id)
	}
	return ids
}

// owner returns the name of the account of a session.
func (t *table) owner(id string, accounts []Account) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.expire(accounts)
	for _, s := range t.sessions {
		if s.id == id {
			return s.name, true
		}
	}
	return "", false
}

func (t *table) remove(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sessions = slices.DeleteFunc(t.sessions, func(s *session) bool { return s.id == id })
}

func (q *request) login() {
	sent, _, ok := q.object()
	if !ok {
		return
	}
	var given map[string]any
	_ = json.Unmarshal(sent, &given) // object has read it; without one there are no properties
	var credentials [2]string
	for i, property := range []string{"UserName", "Password"} {
		v, there := given[property]
		if !there {
			q.fail(problem(http.StatusBadRequest, "PropertyMissing", property))
			return
		}
		if credentials[i], ok = v.(string); !ok {
			// The value is not quoted, as it may be a password.
			q.fail(problem(http.StatusBadRequest, "PropertyValueTypeError", "******", property))
			return
		}
	}
	name, password := credentials[0], credentials[1]
	who := find(q.users, name, hasPassword(sha256.Sum256([]byte(password))))
	if who == nil {
		q.fail(problem(http.StatusUnauthorized, "AccessUnauthorized"))
		return
	}
	id, token, ok := q.table.add(name, password, q.users)
	if !ok {
		q.fail(problem(http.StatusServiceUnavailable, "SessionLimitExceeded"))
		return
	}
	b, err := json.Marshal(sessionResource(id, name))
	if err != nil {
		q.internal("a session cannot be written", err)
		return
	}
	q.w.Header().Set("Location", sessionsPath+"/"+id)
	q.w.Header().Set("X-Auth-Token", token)
	q.send(http.StatusCreated, "application/json", b)
}

// logout ends the session at the path. Anybody may end their own, and an administrator any.
func (q *request) logout() {
	id := q.path[len(sessionsPath)+1:]
	name, ok := q.table.owner(id, q.users)
	switch {
	case !ok:
		q.notFound()
	case name != q.who.name && q.who.role != Administrator:
		q.fail(problem(http.StatusForbidden, "InsufficientPrivilege"))
	default:
		q.table.remove(id)
		q.w.WriteHeader(http.StatusNoContent)
	}
}
