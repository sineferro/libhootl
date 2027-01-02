// SPDX-License-Identifier: BSD-3-Clause

package snmp

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"github.com/sineferro/libhootl/clock"
)

const (
	// maxDatagram is the most bytes of a request.
	maxDatagram = 8192
	// maxSetText is the most bytes of a text that is set.
	maxSetText = 1024

	// defaultMaxAnswer is what one Ethernet frame carries over UDP and IPv4.
	defaultMaxAnswer = 1472
	// minAnswer is the size that every SNMP program has to accept (RFC 3417, section 3.2).
	minAnswer = 484
	// mostAnswer is the most that UDP carries over IPv4.
	mostAnswer = 65507
)

// Status is the error-status of a response (RFC 3416, section 3).
type Status uint8

// The statuses with which a View refuses a SET.
const (
	StatusNoAccess            Status = 6
	StatusWrongType           Status = 7
	StatusWrongLength         Status = 8
	StatusWrongValue          Status = 10
	StatusNoCreation          Status = 11
	StatusInconsistentValue   Status = 12
	StatusResourceUnavailable Status = 13
	StatusNotWritable         Status = 17
	StatusInconsistentName    Status = 18
)

const (
	statusTooBig       Status = 1
	statusGenErr       Status = 5
	statusCommitFailed Status = 14
)

// SetError is why a View refuses a SET.
type SetError struct {
	Status Status
	// Index is the place of the binding that is refused, in the slice that was given, from 0.
	Index int
}

func (e *SetError) Error() string {
	return fmt.Sprintf("snmp: binding %d of a SET is refused with status %d", e.Index, e.Status)
}

// View is all that an agent shows, at one instant. Nothing of it changes, but by the commit that Check returns.
type View interface {
	// Get returns the value of an instance, or NoSuchObject or NoSuchInstance if there is none of this name.
	Get(OID) Value
	// Next returns the first instance after the name, in the order of OID.Compare, and false if none is. The name may be
	// empty or any other that is no instance.
	Next(after OID) (Binding, bool)
	// Check says what is wrong with a SET, without doing any of it. A *SetError says which binding and why, and any other
	// error is answered as genErr. The commit does all of the SET or, with an error, nothing of it. The agent has checked
	// that no name comes twice.
	Check([]Binding) (commit func() error, err error)
}

// Community is a name that a client of version 2c gives, and what it may do. It is sent as plain text.
type Community struct {
	Name  string
	Write bool
}

// Config is what New makes an Agent of. It needs a community or a user.
type Config struct {
	// View returns what there is to see now. It is called once for each request that is served.
	View        func() View
	Communities []Community
	// Users are those of version 3. Without one, that version is not served.
	Users []User
	// Engine is needed with Users.
	Engine Engine
	// Clock gives the time of the engine of version 3, whose second is the real one also where what is shown runs faster. Nil
	// is the real clock.
	Clock clock.Clock
	// MaxAnswer is the most bytes of an answer, 484 to 65507. Zero is 1472.
	MaxAnswer int
}

// Agent answers requests of SNMP version 2c and 3: Get, GetNext, GetBulk and Set. It may be used by several at once if View
// and what it returns may.
type Agent struct {
	view      func() View
	write     map[string]bool // by community
	users     map[string]*usmUser
	engine    Engine
	clock     clock.Clock
	started   time.Time
	maxAnswer int

	refused [reports]atomic.Uint32
	salt    atomic.Uint64
}

// New makes an Agent. Making the key of a password takes some milliseconds. Its errors never quote a community, a user or a
// password.
func New(c Config) (*Agent, error) {
	a := &Agent{view: c.View, write: map[string]bool{}, users: map[string]*usmUser{}, clock: c.Clock, maxAnswer: c.MaxAnswer,
		engine: Engine{ID: slices.Clone(c.Engine.ID), Boots: c.Engine.Boots}}
	if a.maxAnswer == 0 {
		a.maxAnswer = defaultMaxAnswer
	}
	if a.clock == nil {
		a.clock = clock.Real()
	}
	a.started = a.clock.Now()
	// Engines of one name that start in one second have one key, boots and time, so a salt counts on from a random number
	// (RFC 3826, section 3.1.2.1).
	var salt [saltSize]byte
	_, _ = rand.Read(salt[:]) // it never fails
	a.salt.Store(binary.BigEndian.Uint64(salt[:]))
	switch {
	case c.View == nil:
		return nil, errors.New("snmp: no View")
	case len(c.Communities) == 0 && len(c.Users) == 0:
		return nil, errors.New("snmp: no community and no user, so nobody could ask")
	case a.maxAnswer < minAnswer || a.maxAnswer > mostAnswer:
		return nil, fmt.Errorf("%w: MaxAnswer is not within %d to %d", ErrValue, minAnswer, mostAnswer)
	case len(c.Users) != 0 && (len(a.engine.ID) < minEngineID || len(a.engine.ID) > maxEngineID || a.engine.Boots > maxBoots):
		return nil, fmt.Errorf("%w: users need an engine ID of 5 to 32 bytes and boots of 31 bits", ErrValue)
	}
	for _, community := range c.Communities {
		if _, twice := a.write[community.Name]; twice || community.Name == "" {
			return nil, fmt.Errorf("%w: a community is empty or there twice", ErrValue)
		}
		a.write[community.Name] = community.Write
	}
	for i, u := range c.Users {
		if _, twice := a.users[u.Name]; twice {
			return nil, fmt.Errorf("%w: user %d has the name of another", ErrValue, i+1)
		}
		user, err := newUser(u, a.engine.ID)
		if err != nil {
			return nil, fmt.Errorf("%w: user %d: %w", ErrValue, i+1, err)
		}
		a.users[u.Name] = user
	}
	return a, nil
}

// Answer returns the datagram that answers a datagram, or nil to say nothing. Nothing is said to what is longer than 8192
// bytes, is no message of version 2c or 3, or has a community that the agent does not know. A message of version 3 that the
// agent refuses is answered with a report that says why, if the message asks for one.
func (a *Agent) Answer(datagram []byte) []byte {
	if len(datagram) > maxDatagram {
		return nil
	}
	if isVersion3(datagram) {
		return a.answerSecured(datagram)
	}
	community, request, err := decodeMessage(datagram)
	if err != nil && !errors.Is(err, errTooMany) {
		return nil
	}
	write, known := a.write[string(community)]
	if !known {
		return nil
	}
	return a.respond(exchange{envelope: communityEnvelope(community), request: request, limit: a.maxAnswer}, write, err != nil)
}

// respond answers a request of a client that is known.
func (a *Agent) respond(e exchange, write, tooMany bool) []byte {
	request := e.request
	switch {
	case request.kind == pduResponse || request.kind == pduReport:
		return nil
	case tooMany:
		return e.tooBig()
	case request.kind == pduSet:
		return e.set(a.view, write)
	case request.kind == pduBulk:
		return e.bulk(a.view())
	}
	return e.get(a.view())
}

// exchange is a request that is to be answered.
type exchange struct {
	envelope envelope
	request  pdu
	limit    int
}

func (e exchange) response(status Status, index int) pdu {
	return pdu{kind: pduResponse, requestID: e.request.requestID, status: int32(status), index: int32(index)}
}

// size is the bytes of an answer whose list of bindings has n.
func (e exchange) size(status Status, index, n int) int {
	return e.envelope.size(pduSize(e.response(status, index), n))
}

// write writes the answer with the list.
func (e exchange) write(status Status, index int, list []byte) []byte {
	return e.envelope.wrap(encodePDU(e.response(status, index), list))
}

// send writes the answer, or tooBig if it is longer than the limit.
func (e exchange) send(status Status, index int, list []byte) []byte {
	if e.size(status, index, len(list)) > e.limit {
		return e.tooBig()
	}
	return e.write(status, index, list)
}

// tooBig has no bindings. If even that is over the limit, nothing is said (RFC 3416, section 4.2.1).
func (e exchange) tooBig() []byte {
	if e.size(statusTooBig, 0, 0) > e.limit {
		return nil
	}
	return e.write(statusTooBig, 0, nil)
}

// echo is the bindings of the request, as they are written.
func (e exchange) echo() (list []byte) {
	for _, b := range e.request.bindings {
		// What was read can be written.
		list, _ = appendBinding(list, b)
	}
	return list
}

// fail answers with the bindings of the request and the place of the one at fault, from 1, or 0 for none.
func (e exchange) fail(status Status, index int) []byte { return e.send(status, index, e.echo()) }

// next is what follows a name: an instance, or the name with EndOfView. It is false if the View does not go forward, which
// would have a walk go on without end.
func next(view View, after OID) (Binding, bool) {
	b, ok := view.Next(after)
	if !ok {
		return Binding{OID: after, Value: EndOfView}, true
	}
	return b, b.OID.Compare(after) > 0
}

func (e exchange) get(view View) []byte {
	var list []byte
	for i, asked := range e.request.bindings {
		b, ok := Binding{OID: asked.OID}, true
		if e.request.kind == pduGet {
			b.Value = view.Get(asked.OID)
		} else {
			b, ok = next(view, asked.OID)
		}
		written, err := appendBinding(list, b)
		if !ok || err != nil {
			return e.fail(statusGenErr, i+1)
		}
		list = written
	}
	return e.send(0, 0, list)
}

// bulk answers with as many bindings as fit (RFC 3416, section 4.2.3): what follows each of the first names once, and then, in
// rounds, what follows the others.
func (e exchange) bulk(view View) []byte {
	asked := e.request.bindings
	once := min(max(int(e.request.status), 0), len(asked))
	repeated := len(asked) - once
	names := make([]OID, len(asked))
	for i, b := range asked {
		names[i] = b.OID
	}
	var list []byte
	ended := false
	// Each turn adds to the answer or ends it, so the limit of the answer bounds the turns, whatever the request says.
	for n := 0; ; n++ {
		i := n
		if n >= once {
			if repeated == 0 {
				break
			}
			round, column := (n-once)/repeated, (n-once)%repeated
			if column == 0 {
				// A round of nothing but EndOfView would only be followed by the same.
				if round >= int(e.request.index) || ended {
					break
				}
				ended = true
			}
			i = once + column
		}
		b, ok := next(view, names[i])
		one, err := appendBinding(nil, b)
		if !ok || err != nil {
			return e.fail(statusGenErr, i+1)
		}
		if e.size(0, 0, len(list)+len(one)) > e.limit {
			// With no binding at all, a walk would ask for the same again, without end.
			if len(list) == 0 {
				return e.tooBig()
			}
			break
		}
		list = append(list, one...)
		names[i] = b.OID
		ended = ended && b.Value.kind == KindEndOfView
	}
	return e.send(0, 0, list)
}

// set does all of a SET or nothing of it. Each rule is asked before the commit, also whether the answer can be sent.
func (e exchange) set(view func() View, write bool) []byte {
	bindings := e.request.bindings
	if !write {
		return e.fail(StatusNoAccess, min(1, len(bindings)))
	}
	// The answer of a SET that was done repeats the request, and that of one that was refused differs in two small numbers.
	if e.size(0, 0, len(e.echo())) > e.limit {
		return e.tooBig()
	}
	for i, b := range bindings {
		switch {
		case b.Value.kind >= KindNoSuchObject:
			return e.fail(StatusWrongType, i+1)
		case len(b.Value.Text()) > maxSetText:
			return e.fail(StatusWrongLength, i+1)
		case slices.ContainsFunc(bindings[:i], func(other Binding) bool { return other.OID.Compare(b.OID) == 0 }):
			return e.fail(StatusInconsistentValue, i+1)
		}
	}
	commit, err := view().Check(slices.Clone(bindings))
	var refused *SetError
	switch {
	case errors.As(err, &refused):
		return e.fail(refused.Status, refused.Index+1)
	case err != nil:
		return e.fail(statusGenErr, min(1, len(bindings)))
	case commit() != nil:
		return e.fail(statusCommitFailed, 0)
	}
	return e.fail(0, 0)
}
