// SPDX-License-Identifier: BSD-3-Clause

// Version 3: the form of its messages (RFC 3412) and what is done with one, in the order of RFC 3414, section 3.2.

package snmp

import (
	"bytes"
	"crypto/aes"
	"encoding/binary"
	"errors"
	"math"
	"time"
)

const (
	version3 = 3

	flagAuth       = 1
	flagPrivacy    = 2
	flagReportable = 4

	securityModelUSM = 3
)

// report names a counter of what was refused. The report that says so has its name and value.
type report uint8

const (
	unsupportedSecLevel report = iota
	notInTimeWindow
	unknownUserName
	unknownEngineID
	wrongDigest
	decryptionError
	unknownContext
	unknownPDUHandler
	reports
)

var reportNames = [reports]OID{
	unsupportedSecLevel: {1, 3, 6, 1, 6, 3, 15, 1, 1, 1, 0}, // usmStatsUnsupportedSecLevels
	notInTimeWindow:     {1, 3, 6, 1, 6, 3, 15, 1, 1, 2, 0}, // usmStatsNotInTimeWindows
	unknownUserName:     {1, 3, 6, 1, 6, 3, 15, 1, 1, 3, 0}, // usmStatsUnknownUserNames
	unknownEngineID:     {1, 3, 6, 1, 6, 3, 15, 1, 1, 4, 0}, // usmStatsUnknownEngineIDs
	wrongDigest:         {1, 3, 6, 1, 6, 3, 15, 1, 1, 5, 0}, // usmStatsWrongDigests
	decryptionError:     {1, 3, 6, 1, 6, 3, 15, 1, 1, 6, 0}, // usmStatsDecryptionErrors
	unknownContext:      {1, 3, 6, 1, 6, 3, 12, 1, 5, 0},    // snmpUnknownContexts
	unknownPDUHandler:   {1, 3, 6, 1, 6, 3, 11, 2, 1, 3, 0}, // snmpUnknownPDUHandlers
}

// secured is a message of version 3. Its slices share memory with the datagram.
type secured struct {
	id, maxSize int32
	flags       byte
	engineID    []byte
	boots, time int32
	user        []byte
	proof, salt []byte
	// data is the content of the scoped PDU, or with privacy the encrypted bytes of the whole of it.
	data []byte
}

// isVersion3 says whether a datagram begins as a message of version 3.
func isVersion3(b []byte) bool {
	outer := reader{b: b}
	message := reader{b: outer.element(tagSequence)}
	return message.integer() == version3 && message.err == nil
}

func decodeSecured(b []byte) (secured, error) {
	outer := reader{b: b}
	message := reader{b: outer.element(tagSequence)}
	outer.end()
	message.integer()
	global := reader{b: message.element(tagSequence)}
	m := secured{id: global.integer(), maxSize: global.integer()}
	flags := global.element(tagText)
	model := global.integer()
	global.end()
	wrapped := reader{b: message.element(tagText)}
	security := reader{b: wrapped.element(tagSequence)}
	wrapped.end()
	m.engineID = security.element(tagText)
	m.boots, m.time = security.integer(), security.integer()
	m.user = security.element(tagText)
	m.proof = security.element(tagText)
	m.salt = security.element(tagText)
	security.end()
	if err := errors.Join(outer.err, message.err, global.err, wrapped.err, security.err); err != nil {
		return secured{}, err
	}
	if len(flags) != 1 || model != securityModelUSM || m.id < 0 || m.maxSize < minAnswer || m.boots < 0 || m.time < 0 ||
		len(m.engineID) > maxEngineID || len(m.user) > maxUserName {
		return secured{}, malformed("header of version 3")
	}
	m.flags = flags[0]
	tag := byte(tagSequence)
	if m.flags&flagPrivacy != 0 {
		if m.flags&flagAuth == 0 {
			return secured{}, malformed("privacy without authentication")
		}
		tag = tagText
	}
	m.data = message.element(tag)
	message.end()
	return m, message.err
}

// scoped is a PDU with the context that it is meant for.
type scoped struct {
	engineID, name []byte
	pdu            pdu
}

// decodeScoped reads the content of a scoped PDU. With errTooMany it has all but the bindings.
func decodeScoped(content []byte) (scoped, error) {
	r := reader{b: content}
	s := scoped{engineID: r.element(tagText), name: r.element(tagText)}
	kind, body := r.next()
	r.end()
	if r.err != nil {
		return scoped{}, r.err
	}
	var err error
	s.pdu, err = decodePDU(kind, body)
	return s, err
}

// secureEnvelope is what a message of version 3 that the agent sends has around its PDU. All of it is set before the size of an
// answer is asked for, so that the size is that of what is written.
type secureEnvelope struct {
	id, maxSize   int32
	flags         byte
	engineID      []byte
	boots, time   int32
	user          []byte
	contextEngine []byte
	contextName   []byte
	keys          *usmUser // nil unless flags say authentication
	salt          uint64
}

func (v *secureEnvelope) lengths() (proof, salt int) {
	if v.flags&flagAuth != 0 {
		proof = v.keys.digest
	}
	if v.flags&flagPrivacy != 0 {
		salt = saltSize
	}
	return proof, salt
}

func (v *secureEnvelope) header() []byte {
	content := appendInteger(nil, v.id)
	content = appendInteger(content, v.maxSize)
	content = appendElement(content, tagText, []byte{v.flags})
	content = appendInteger(content, securityModelUSM)
	return appendElement(appendInteger(nil, version3), tagSequence, content)
}

func (v *secureEnvelope) size(pduSize int) int {
	var scratch [8]byte
	proof, salt := v.lengths()
	security := elementSize(len(v.engineID)) + len(appendInteger(scratch[:0], v.boots)) +
		len(appendInteger(scratch[:0], v.time)) + elementSize(len(v.user)) + elementSize(proof) + elementSize(salt)
	data := elementSize(elementSize(len(v.contextEngine)) + elementSize(len(v.contextName)) + pduSize)
	if salt != 0 {
		data = elementSize(data)
	}
	return elementSize(len(v.header()) + elementSize(elementSize(security)) + data)
}

func (v *secureEnvelope) wrap(pduElement []byte) []byte {
	content := appendElement(nil, tagText, v.contextEngine)
	content = appendElement(content, tagText, v.contextName)
	data := appendElement(nil, tagSequence, append(content, pduElement...))
	proofLength, saltLength := v.lengths()
	var salt []byte
	if saltLength != 0 {
		salt = binary.BigEndian.AppendUint64(nil, v.salt)
		data = appendElement(nil, tagText, crypt(v.keys.private, initVector(v.boots, v.time, salt), data, false))
	}
	security := appendElement(nil, tagText, v.engineID)
	security = appendInteger(security, v.boots)
	security = appendInteger(security, v.time)
	security = appendElement(security, tagText, v.user)
	security = appendElement(security, tagText, make([]byte, proofLength))
	// Where the proof lies, counted from the end: only the salt and the data follow it.
	after := elementSize(saltLength) + len(data)
	security = appendElement(security, tagText, salt)
	message := appendElement(v.header(), tagText, appendElement(nil, tagSequence, security))
	out := appendElement(nil, tagSequence, append(message, data...))
	if proofLength != 0 {
		at := len(out) - after - proofLength
		copy(out[at:], v.keys.sign(out))
	}
	return out
}

func initVector(boots, engineTime int32, salt []byte) (iv [aes.BlockSize]byte) {
	binary.BigEndian.PutUint32(iv[:4], uint32(boots))
	binary.BigEndian.PutUint32(iv[4:8], uint32(engineTime))
	copy(iv[8:], salt)
	return iv
}

// engineTime is the seconds since the agent was made.
func (a *Agent) engineTime() int32 {
	return int32(min(max(a.clock.Now().Sub(a.started)/time.Second, 0), math.MaxInt32))
}

// envelope is that of a message of the agent to the sender of m. With keys it is authenticated.
func (a *Agent) envelope(m secured, keys *usmUser, private bool) *secureEnvelope {
	v := &secureEnvelope{id: m.id, maxSize: maxDatagram, engineID: a.engine.ID, boots: int32(a.engine.Boots),
		time: a.engineTime(), user: m.user, contextEngine: a.engine.ID, keys: keys}
	if keys != nil {
		v.flags = flagAuth
	}
	if private {
		v.flags |= flagPrivacy
		v.salt = a.salt.Add(1)
	}
	return v
}

// report counts what was refused and says so, if the message asks for that.
func (a *Agent) report(m secured, why report, requestID int32, keys *usmUser) []byte {
	count := a.refused[why].Add(1)
	if m.flags&flagReportable == 0 {
		return nil
	}
	// The name and the number can always be written.
	list, _ := appendBinding(nil, Binding{OID: reportNames[why], Value: Counter(count)})
	return a.envelope(m, keys, false).wrap(encodePDU(pdu{kind: pduReport, requestID: requestID}, list))
}

// answerSecured answers a message of version 3.
func (a *Agent) answerSecured(datagram []byte) []byte {
	m, err := decodeSecured(datagram)
	if err != nil || len(a.users) == 0 {
		return nil
	}
	private := m.flags&flagPrivacy != 0
	// What can be read of a request that is not encrypted gives a report its request ID.
	var s scoped
	var broken error
	if !private {
		s, broken = decodeScoped(m.data)
	}
	id := s.pdu.requestID
	if !bytes.Equal(m.engineID, a.engine.ID) {
		return a.report(m, unknownEngineID, id, nil)
	}
	user, known := a.users[string(m.user)]
	if !known {
		return a.report(m, unknownUserName, id, nil)
	}
	authenticated := m.flags&flagAuth != 0
	if authenticated != (user.hash != nil) || private != (user.private != nil) {
		return a.report(m, unsupportedSecLevel, id, nil)
	}
	var keys *usmUser
	if authenticated {
		if !user.verify(datagram, m.proof) {
			return a.report(m, wrongDigest, id, nil)
		}
		keys = user
		apart := time.Duration(int64(m.time)-int64(a.engineTime())) * time.Second
		if a.engine.Boots == maxBoots || int64(m.boots) != int64(a.engine.Boots) || apart.Abs() > timeWindow {
			return a.report(m, notInTimeWindow, id, keys)
		}
	}
	if private {
		if len(m.salt) != saltSize {
			return a.report(m, decryptionError, id, keys)
		}
		plain := reader{b: crypt(user.private, initVector(m.boots, m.time, m.salt), m.data, true)}
		// Bytes after the PDU may be padding (RFC 3414, section 8.1.1.3).
		content := plain.element(tagSequence)
		s, broken = decodeScoped(content)
		if plain.err != nil || errors.Is(broken, errMalformed) {
			return a.report(m, decryptionError, id, keys)
		}
		id = s.pdu.requestID
	}
	if broken != nil && !errors.Is(broken, errTooMany) {
		return nil
	}
	switch {
	case len(s.engineID) != 0 && !bytes.Equal(s.engineID, a.engine.ID):
		return a.report(m, unknownPDUHandler, id, keys)
	case len(s.name) != 0:
		return a.report(m, unknownContext, id, keys)
	}
	v := a.envelope(m, keys, private)
	v.contextEngine = s.engineID
	limit := min(a.maxAnswer, int(m.maxSize))
	return a.respond(exchange{envelope: v, request: s.pdu, limit: limit}, user.write, broken != nil)
}
