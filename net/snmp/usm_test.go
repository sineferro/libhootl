// SPDX-License-Identifier: BSD-3-Clause

package snmp

import (
	"bytes"
	"crypto/aes"
	"crypto/sha1" //nolint:gosec // as the protocol has it
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
)

// RFC 3414, appendix A.3.2.
func TestPasswordKey(t *testing.T) {
	key := passwordKey(sha1.New, "maplesyrup")
	if want := fromHex("9fb5cc0381497b3793528939ff788d5d79145211"); !bytes.Equal(key, want) {
		t.Errorf("key %x, want %x", key, want)
	}
	got := localize(sha1.New, key, fromHex("000000000000000000000002"))
	if want := fromHex("6695febc9288e36282235fc7151f128497b38f3f"); !bytes.Equal(got, want) {
		t.Errorf("localized %x, want %x", got, want)
	}
}

// The CFB that RFC 3826 names, by the vectors of NIST SP 800-38A, F.3.13, also with a last block that is short.
func TestCrypt(t *testing.T) {
	block, err := aes.NewCipher(fromHex("2b7e151628aed2a6abf7158809cf4f3c"))
	if err != nil {
		t.Fatal(err)
	}
	iv := [16]byte(fromHex("000102030405060708090a0b0c0d0e0f"))
	plain := fromHex("6bc1bee22e409f96e93d7e117393172a ae2d8a571e03ac9c9eb76fac45af8e51 30c81c46a35ce411e5fbc1191a0a52ef" +
		" f69f2445df4f9b17ad2b417be66c3710")
	secret := fromHex("3b3fd92eb72dad20333449f8e83cfb4a c8a64537a0b3a93fcde3cdad9f1ce58b 26751f67a3cbb140b1808cf187a4f4df" +
		" c04b05357c5d1c0eeac4c66f9ff7f2e6")
	for _, n := range []int{len(plain), 37, 0} {
		if got := crypt(block, iv, plain[:n], false); !bytes.Equal(got, secret[:n]) {
			t.Errorf("%d bytes encrypted to %x", n, got)
		}
		if got := crypt(block, iv, secret[:n], true); !bytes.Equal(got, plain[:n]) {
			t.Errorf("%d bytes decrypted to %x", n, got)
		}
	}
}

const (
	password = "authpassword"
	secret   = "privpassword"
)

var epoch = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

// testEngine is that of the recorded requests.
func testEngine() Engine { return Engine{ID: fromHex("80007ed90474657374"), Boots: 5} }

func users(auth AuthProtocol) []User {
	return []User{
		{Name: "operator", Auth: auth, AuthSecret: password, Privacy: AES128, PrivacySecret: secret, Write: true},
		{Name: "signer", Auth: auth, AuthSecret: password},
		{Name: "anyone"},
	}
}

// secureAgent is an agent whose engine has run for 1000 seconds.
func secureAgent(t testing.TB, view func() View, auth AuthProtocol) (*Agent, *clock.Driven) {
	t.Helper()
	c := clock.NewDriven(epoch)
	a, err := New(Config{View: view, Users: users(auth), Engine: testEngine(), Clock: c})
	if err != nil {
		t.Fatal(err)
	}
	c.Advance(1000 * time.Second)
	return a, c
}

// client writes messages of version 3 as a user of an agent, and reads the answers.
type client struct {
	t    testing.TB
	a    *Agent
	user string
	// flags, boots, time and engine are those of the next message.
	flags       byte
	engine      []byte
	boots, time int32
	keys        *usmUser
	maxSize     int32
	context     scoped
	salt        uint64
}

// login is a client of an agent of users(auth) that knows what it needs to, as after a discovery.
func login(t testing.TB, a *Agent, auth AuthProtocol, name string) *client {
	t.Helper()
	c := &client{t: t, a: a, user: name, flags: flagReportable, engine: testEngine().ID, boots: 5, time: 1000, maxSize: 65507,
		context: scoped{engineID: testEngine().ID}}
	for _, u := range users(auth) {
		if u.Name != name {
			continue
		}
		keys, err := newUser(u, testEngine().ID)
		if err != nil {
			t.Fatal(err)
		}
		c.keys = keys
		if u.Auth != NoAuth {
			c.flags |= flagAuth
		}
		if u.Privacy != NoPrivacy {
			c.flags |= flagPrivacy
		}
	}
	return c
}

// message writes a request.
func (c *client) message(request pdu) []byte {
	c.t.Helper()
	var list []byte
	for _, b := range request.bindings {
		var err error
		if list, err = appendBinding(list, b); err != nil {
			c.t.Fatal(err)
		}
	}
	c.salt++
	v := &secureEnvelope{id: 9, maxSize: c.maxSize, flags: c.flags, engineID: c.engine, boots: c.boots, time: c.time,
		user:          []byte(c.user),
		contextEngine: c.context.engineID, contextName: c.context.name, keys: c.keys, salt: c.salt}
	return v.wrap(encodePDU(request, list))
}

// read reads an answer, after it has checked its proof and decrypted it with the keys of the client.
func (c *client) read(b []byte) (secured, pdu) {
	c.t.Helper()
	m, err := decodeSecured(b)
	if err != nil {
		c.t.Fatalf("an answer that cannot be read: %x: %v", b, err)
	}
	if !bytes.Equal(m.engineID, testEngine().ID) || m.id != 9 || m.flags&flagReportable != 0 || m.maxSize != maxDatagram {
		c.t.Fatalf("header of an answer: %+v", m)
	}
	if m.flags&flagAuth != 0 && !c.keys.verify(b, m.proof) {
		c.t.Fatal("an answer with a wrong digest")
	}
	data := m.data
	if m.flags&flagPrivacy != 0 {
		plain := reader{b: crypt(c.keys.private, initVector(m.boots, m.time, m.salt), data, true)}
		data = plain.element(tagSequence)
		plain.end()
		if plain.err != nil {
			c.t.Fatal(plain.err)
		}
	}
	s, err := decodeScoped(data)
	if err != nil {
		c.t.Fatal(err)
	}
	return m, s.pdu
}

// ask sends a message that has to be signed again if its header was changed after it was written.
func (c *client) ask(request pdu) (secured, pdu) {
	c.t.Helper()
	answer := c.a.Answer(c.message(request))
	if answer == nil {
		c.t.Fatal("no answer")
	}
	return c.read(answer)
}

func getRows() pdu { return pdu{kind: pduGet, requestID: 77, bindings: asks(OID{1, 3, 1})} }

func setRow() pdu {
	return pdu{kind: pduSet, requestID: 77, bindings: []Binding{set(OID{1, 3, 1}, Text("two"))}}
}

// Requests that snmpget of net-snmp 5.9.5.2 sent once it had learned the time from a report: the user operator of engine
// 80007ed90474657374, at boots 5 and time 1000, for 1.3.6.1.2.1.1.5.0.
var recorded = []struct {
	name    string
	auth    AuthProtocol
	private bool
	wire    string
}{
	{"SHA-1", SHA1, false,
		"30730201033011020462afdb00020300ffe3040105020103042e302c040980007ed90474657374020105020203e804086f70657261746f" +
			"72040c5f7a95347a6272890708898f0400302b040980007ed904746573740400a01c02046ee1bb4d020100020100300e300c06082b0601" +
			"02010105000500"},
	{"SHA-1, AES", SHA1, true,
		"307d0201033011020472fceb85020300ffe304010702010304363034040980007ed90474657374020105020203e804086f70657261746f" +
			"72040cf819e372fd04c279c29400630408750a541b9f3179d6042d31e2721b8baeea47c34b20916c91ab6c0e1b0088fa3a9bc7dc5b940e" +
			"64e0ea1709fd9a8f81629e86dc8a04c355"},
	{"SHA-256", SHA256, false,
		"307f020103301102044b0cc1a2020300ffe3040105020103043a3038040980007ed90474657374020105020203e804086f70657261746f" +
			"72041851c914347c0f4b243b2ac4639e47e1ce03bccabe33c594fa0400302b040980007ed904746573740400a01c02046529cfba020100" +
			"020100300e300c06082b060102010105000500"},
	{"SHA-256, AES", SHA256, true,
		"308189020103301102047dabb737020300ffe304010702010304423040040980007ed90474657374020105020203e804086f7065726174" +
			"6f720418681ee5e5f5e5a125973d1aff1c320df541340762e9fc2aff0408e70f53d0a68955a8042d6f26c9cfcfc26370e0ec39aa000c24" +
			"31f03b9fa5b5dd5c926c96fa924cd0969e4425ea2279309653dc9448817e"},
	{"SHA-512, AES", SHA512, true,
		"3081a002010330100203209c38020300ffe3040107020103045a3058040980007ed90474657374020105020203e804086f70657261746f" +
			"72043011f5036dd3c91552575f2767b1af0f03741dfd6e1b4e00aa8a1dc2d95cbd6cf98419c2f8c3a5f1bd02a825b1b2214465040827c9" +
			"15253263bd5f042d157be0ead7867d5ea105b8515f24d3883000f6303c1d0825718e1f4ad9d3396884823b27442bb16190de07f3c0"},
}

func TestRecorded(t *testing.T) {
	sysName := OID{1, 3, 6, 1, 2, 1, 1, 5, 0}
	view := &table{rows: []Binding{set(sysName, Text("strip"))}}
	for _, c := range recorded {
		t.Run(c.name, func(t *testing.T) {
			// net-snmp was the user "operator" also where it did not encrypt.
			a, err := New(Config{View: view.view, Engine: testEngine(), Clock: clock.NewDriven(epoch),
				Users: []User{{Name: "operator", Auth: c.auth, AuthSecret: password}}})
			if c.private {
				a, err = New(Config{View: view.view, Engine: testEngine(), Clock: clock.NewDriven(epoch), Users: users(c.auth)})
			}
			if err != nil {
				t.Fatal(err)
			}
			a.started = epoch.Add(-1000 * time.Second)
			wire := fromHex(c.wire)
			answer := a.Answer(wire)
			m, err := decodeSecured(answer)
			if err != nil {
				t.Fatal(err)
			}
			keys := a.users["operator"]
			data := m.data
			if c.private {
				plain := reader{b: crypt(keys.private, initVector(m.boots, m.time, m.salt), data, true)}
				data = plain.element(tagSequence)
			}
			s, err := decodeScoped(data)
			if err != nil || s.pdu.kind != pduResponse || !keys.verify(answer, m.proof) {
				t.Fatalf("%+v, %v", s.pdu, err)
			}
			wantAnswer(t, &s.pdu, 0, 0, view.rows)
			// One bit of the proof, or of what it is the proof of, is enough.
			request, _ := decodeSecured(wire)
			for _, at := range []int{cap(wire) - cap(request.proof), len(wire) - 1} {
				changed := bytes.Clone(wire)
				changed[at] ^= 1
				refusal, _ := decodeSecured(a.Answer(changed))
				if !bytes.Contains(refusal.data, fromHex("2b060106030f01010500")) {
					t.Errorf("byte %d changed: %x", at, refusal.data)
				}
			}
		})
	}
}

// Each level answers its own user, and encrypts as it was asked.
func TestLevels(t *testing.T) {
	for _, auth := range []AuthProtocol{SHA1, SHA256, SHA512} {
		for name, flags := range map[string]byte{"anyone": 0, "signer": flagAuth, "operator": flagAuth | flagPrivacy} {
			v := threeRows()
			a, _ := secureAgent(t, v.view, auth)
			c := login(t, a, auth, name)
			request := c.message(getRows())
			if (name == "operator") == bytes.Contains(request, []byte{6, 2, 0x2b, 1}) {
				t.Fatalf("%s: a request that is not encrypted as its level has it: %x", name, request)
			}
			answer := a.Answer(request)
			if (name == "operator") == bytes.Contains(answer, []byte("strip")) {
				t.Errorf("%s: an answer that is not encrypted as its level has it: %x", name, answer)
			}
			m, got := c.read(answer)
			if m.flags != flags || m.boots != 5 || m.time != 1000 {
				t.Errorf("%s: %+v", name, m)
			}
			wantAnswer(t, &got, 0, 0, v.rows[:1])
			_, got = c.ask(setRow())
			if name == "operator" {
				wantAnswer(t, &got, 0, 0, setRow().bindings)
			} else {
				wantAnswer(t, &got, StatusNoAccess, 1, setRow().bindings)
			}
			if want := map[bool]int{true: 1}[name == "operator"]; v.commits != want {
				t.Errorf("%s: %d commits, want %d", name, v.commits, want)
			}
		}
	}
}

// A salt is never used twice, also by answers that are made at once.
func TestSalt(t *testing.T) {
	a, _ := secureAgent(t, func() View { return threeRows() }, SHA256)
	c := login(t, a, SHA256, "operator")
	request := c.message(getRows())
	answers := make([][]byte, 16)
	var group sync.WaitGroup
	for i := range answers {
		group.Go(func() { answers[i] = a.Answer(request) })
	}
	group.Wait()
	salts := map[string]bool{}
	for _, answer := range answers {
		m, _ := c.read(answer)
		salts[string(m.salt)] = true
	}
	if len(salts) != len(answers) {
		t.Errorf("%d salts for %d answers", len(salts), len(answers))
	}
}

// Two engines of one name that start in one second have one key, boots and time, so their salts must not begin alike.
func TestSaltBegins(t *testing.T) {
	salts := map[string]bool{}
	for range 2 {
		a, _ := secureAgent(t, func() View { return threeRows() }, SHA256)
		m, _ := login(t, a, SHA256, "operator").ask(getRows())
		salts[string(m.salt)] = true
	}
	if len(salts) != 2 {
		t.Errorf("two agents began with the same salt: %d of 2 differ", len(salts))
	}
}

// A client that knows nothing learns the engine, its boots and its time from the report to a request that names no engine.
func TestDiscovery(t *testing.T) {
	v := threeRows()
	a, _ := secureAgent(t, v.view, SHA256)
	c := &client{t: t, a: a, flags: flagReportable, maxSize: 484}
	for count := range uint32(2) {
		m, got := c.ask(pdu{kind: pduGet, requestID: 41})
		want := []Binding{set(reportNames[unknownEngineID], Counter(count+1))}
		if m.flags != 0 || m.boots != 5 || m.time != 1000 || got.kind != pduReport || got.requestID != 41 {
			t.Errorf("%+v, %+v", m, got)
		}
		wantBindings(t, got.bindings, want)
	}
	if v.views != 0 {
		t.Error("the View was asked")
	}
}

func wantBindings(t *testing.T, got, want []Binding) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("bindings %v, want %v", got, want)
	}
}

func TestReports(t *testing.T) {
	other := func(u User) *usmUser {
		keys, err := newUser(u, testEngine().ID)
		if err != nil {
			t.Fatal(err)
		}
		return keys
	}
	wrongAuth := other(User{Name: "x", Auth: SHA256, AuthSecret: "not the password", Privacy: AES128, PrivacySecret: secret})
	wrongPrivacy := other(User{Name: "x", Auth: SHA256, AuthSecret: password, Privacy: AES128, PrivacySecret: "not the password"})
	short := other(User{Name: "x", Auth: SHA1, AuthSecret: password, Privacy: AES128, PrivacySecret: secret})
	// requestID is what a report can know of a request: nothing, if that is encrypted and stays so.
	for _, c := range []struct {
		name, user string
		change     func(*client)
		why        report
		signed     bool
		requestID  int32
	}{
		{"another engine", "signer", func(c *client) { c.engine = fromHex("80007ed90478") }, unknownEngineID, false, 77},
		{"another engine, encrypted", "operator", func(c *client) { c.engine = nil }, unknownEngineID, false, 0},
		{"an unknown user", "signer", func(c *client) { c.user = "Signer" }, unknownUserName, false, 77},
		{"no proof of a user with one", "signer", func(c *client) { c.flags = flagReportable }, unsupportedSecLevel, false, 77},
		{"no privacy of a user with it", "operator", func(c *client) { c.flags &^= flagPrivacy }, unsupportedSecLevel, false, 77},
		{"a proof of a user without", "anyone", func(c *client) { c.flags |= flagAuth; c.keys = short }, unsupportedSecLevel,
			false, 77},
		{"privacy of a user without", "signer", func(c *client) {
			c.flags |= flagPrivacy
			c.keys = short
		}, unsupportedSecLevel, false, 0},
		{"a wrong password", "signer", func(c *client) { c.keys = wrongAuth }, wrongDigest, false, 77},
		{"a digest of another length", "signer", func(c *client) { c.keys = short }, wrongDigest, false, 77},
		{"a wrong password of privacy", "operator", func(c *client) { c.keys = wrongPrivacy }, decryptionError, true, 0},
		{"late", "signer", func(c *client) { c.time = 849 }, notInTimeWindow, true, 77},
		{"other boots", "operator", func(c *client) { c.boots = 4 }, notInTimeWindow, true, 0},
		{"another context", "operator", func(c *client) { c.context.name = []byte("bridge1") }, unknownContext, true, 77},
		{"another context engine", "signer", func(c *client) { c.context.engineID = []byte("other") }, unknownPDUHandler,
			true, 77},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := threeRows()
			a, _ := secureAgent(t, v.view, SHA256)
			wrong := login(t, a, SHA256, c.user)
			c.change(wrong)
			request := setRow()
			m, got := wrong.message(request), pdu{}
			answer := a.Answer(m)
			if answer == nil {
				t.Fatal("no answer")
			}
			// The report is read as the user would read it, with the right keys.
			reply, got := login(t, a, SHA256, map[bool]string{true: "signer", false: "anyone"}[c.signed]).read(answer)
			if reply.flags != map[bool]byte{true: flagAuth}[c.signed] || reply.boots != 5 || reply.time != 1000 ||
				got.kind != pduReport || got.requestID != c.requestID || string(reply.user) != wrong.user {
				t.Errorf("%+v, %+v", reply, got)
			}
			wantBindings(t, got.bindings, []Binding{set(reportNames[c.why], Counter(1))})
			// Who does not ask for a report gets none, and nothing is done either way.
			wrong.flags &^= flagReportable
			if silent := a.Answer(wrong.message(request)); silent != nil {
				t.Errorf("a report that was not asked for: %x", silent)
			}
			if v.views != 0 || v.commits != 0 {
				t.Errorf("%d views, %d commits", v.views, v.commits)
			}
		})
	}
}

// A message is served within 150 seconds of the time of the engine, and again if it comes twice within them: nothing else of
// it is kept. A report of the time is signed, so that a client can take over the time from it.
func TestTimeWindow(t *testing.T) {
	v := threeRows()
	a, c := secureAgent(t, v.view, SHA256)
	served := func(request []byte, want bool) {
		t.Helper()
		_, got := login(t, a, SHA256, "operator").read(a.Answer(request))
		if (got.kind == pduResponse) != want {
			t.Errorf("at %d s served %t, want %t", a.engineTime(), got.kind == pduResponse, want)
		}
	}
	at := func(seconds int32) []byte {
		u := login(t, a, SHA256, "operator")
		u.time = seconds
		return u.message(setRow())
	}
	for seconds, want := range map[int32]bool{850: true, 849: false, 1150: true, 1151: false} {
		served(at(seconds), want)
	}
	heard := at(1000)
	served(heard, true)
	c.Advance(150 * time.Second)
	served(heard, true)
	c.Advance(time.Second)
	served(heard, false)
	if v.commits != 4 {
		t.Errorf("%d commits", v.commits)
	}
}

// An engine whose boots are at their end accepts nothing that is signed, as none can tell its starts apart.
func TestMostBoots(t *testing.T) {
	a, err := New(Config{View: threeRows().view, Users: users(SHA256), Clock: clock.NewDriven(epoch),
		Engine: Engine{ID: testEngine().ID, Boots: math.MaxInt32}})
	if err != nil {
		t.Fatal(err)
	}
	c := login(t, a, SHA256, "signer")
	c.boots, c.time = math.MaxInt32, 0
	answer := a.Answer(c.message(getRows()))
	if m, err := decodeSecured(answer); err != nil || !bytes.Contains(m.data, fromHex("2b060106030f01010200")) {
		t.Errorf("%x, %v", answer, err)
	}
}

// An answer is no longer than the client accepts, to the byte, encrypted or not.
func TestAnswerSize(t *testing.T) {
	v := wide(100, 92)
	for _, name := range []string{"anyone", "signer", "operator"} {
		a, _ := secureAgent(t, v.view, SHA512)
		c := login(t, a, SHA512, name)
		bulk := pdu{kind: pduBulk, requestID: 77, index: math.MaxInt32, bindings: asks(OID{1, 3})}
		c.maxSize = 1200
		full := a.Answer(c.message(bulk))
		_, got := c.read(full)
		n := len(got.bindings)
		if n < 8 || len(full) > 1200 || len(full) <= 1100 {
			t.Errorf("%s: %d bindings in %d bytes", name, n, len(full))
		}
		for _, want := range []struct{ most, bindings int }{{len(full), n}, {len(full) - 1, n - 1}} {
			c.maxSize = int32(want.most)
			_, got = c.ask(bulk)
			wantAnswer(t, &got, 0, 0, v.rows[:want.bindings])
		}
		// A Get has all of its bindings or is tooBig.
		c.maxSize = 484
		four := asks(v.rows[0].OID, v.rows[1].OID, v.rows[2].OID, v.rows[3].OID)
		_, got = c.ask(pdu{kind: pduGet, requestID: 77, bindings: four})
		wantAnswer(t, &got, statusTooBig, 0, nil)
		many := make([]OID, 129)
		for i := range many {
			many[i] = OID{1, 3}
		}
		c.maxSize = 65507
		_, got = c.ask(pdu{kind: pduGet, requestID: 77, bindings: asks(many...)})
		wantAnswer(t, &got, statusTooBig, 0, nil)
	}
}

// What is not a message that can be answered at all gets nothing, not even a report, and the View is not asked for.
func TestSecuredSilence(t *testing.T) {
	v := threeRows()
	a, _ := secureAgent(t, v.view, SHA256)
	c := login(t, a, SHA256, "operator")
	request := c.message(getRows())
	for n := range len(request) {
		if got := a.Answer(request[:n]); got != nil {
			t.Fatalf("cut to %d bytes: answered %x", n, got)
		}
	}
	plain := login(t, a, SHA256, "anyone")
	good := plain.message(getRows())
	change := func(old, changed string) []byte {
		b := bytes.Replace(good, fromHex(old), fromHex(changed), 1)
		if bytes.Equal(b, good) {
			t.Fatalf("no %s in %x", old, good)
		}
		return b
	}
	plain.maxSize = 483
	small := plain.message(getRows())
	response := login(t, a, SHA256, "anyone").message(pdu{kind: pduResponse})
	inform := login(t, a, SHA256, "operator").message(pdu{kind: 0xa6})
	privacyAlone := login(t, a, SHA256, "operator")
	privacyAlone.flags &^= flagAuth
	for name, b := range map[string][]byte{
		"another security model": change("040104 020103", "040104 020101"),
		"flags of two bytes":     change("040104 020103", "04020400 0103"),
		"a size too small":       small,
		"privacy without proof":  privacyAlone.message(getRows()),
		"a response":             response,
		"an inform, encrypted":   inform,
		"bytes after":            append(bytes.Clone(good), 0),
	} {
		if got := a.Answer(b); got != nil {
			t.Errorf("%s: answered %x", name, got)
		}
	}
	if v.views != 0 || a.Answer(good) == nil {
		t.Errorf("%d views, and the request as it should be got no answer or was the first", v.views)
	}
	communityOnly := agent(t, v.view, 0)
	if got := communityOnly.Answer(good); got != nil {
		t.Errorf("an agent without users answered %x", got)
	}
}

// Neither an error nor anything that is printed has a password or a key.
func TestSecretsStayPut(t *testing.T) {
	c := Config{View: threeRows().view, Users: users(SHA256), Engine: testEngine()}
	a, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	key := a.users["operator"].authKey
	printed := fmt.Sprintf("%v %+v %#v %s %q %v %+v %#v %+v", c, c, c.Users, c.Users[0], &c.Users[0], a, a, a, a.users)
	for _, s := range []string{password, secret, fmt.Sprintf("%x", password), fmt.Sprintf("%d", []byte(password)),
		fmt.Sprintf("%x", key), strings.Trim(fmt.Sprintf("%d", key), "[]"), fmt.Sprintf("%#x, %#x", key[0], key[1])} {
		if strings.Contains(printed, s) {
			t.Errorf("printed: %s in %s", s, printed)
		}
	}
	if !strings.Contains(fmt.Sprint(c.Users[0]), "operator") {
		t.Error("a User is printed without its name")
	}
}

func TestNewWithUsers(t *testing.T) {
	view, engine := threeRows().view, testEngine()
	good := User{Name: "u", Auth: SHA1, AuthSecret: "s3cret-s3cret", Privacy: AES128, PrivacySecret: "s3cret-s3cret"}
	with := func(change func(*User)) Config {
		u := good
		change(&u)
		return Config{View: view, Engine: engine, Users: []User{u}}
	}
	for name, c := range map[string]Config{
		"no name":                     with(func(u *User) { u.Name = "" }),
		"a name of 33 bytes":          with(func(u *User) { u.Name = strings.Repeat("n", 33) }),
		"a name twice":                {View: view, Engine: engine, Users: []User{good, good}},
		"an unknown protocol":         with(func(u *User) { u.Auth = SHA512 + 1 }),
		"an unknown privacy":          with(func(u *User) { u.Privacy = AES128 + 1 }),
		"privacy without auth":        with(func(u *User) { u.Auth, u.AuthSecret = NoAuth, "" }),
		"a password without protocol": {View: view, Engine: engine, Users: []User{{Name: "u", AuthSecret: "s3cret-s3cret"}}},
		"privacy password alone":      with(func(u *User) { u.Privacy = NoPrivacy }),
		"a short password":            with(func(u *User) { u.AuthSecret = "s3cret7" }),
		"a short privacy password":    with(func(u *User) { u.PrivacySecret = "s3cret7" }),
		"no engine":                   {View: view, Users: []User{good}},
		"an engine ID of 4":           {View: view, Users: []User{good}, Engine: Engine{ID: make([]byte, 4)}},
		"an engine ID of 33":          {View: view, Users: []User{good}, Engine: Engine{ID: make([]byte, 33)}},
		"boots of 32 bits":            {View: view, Users: []User{good}, Engine: Engine{ID: engine.ID, Boots: math.MaxInt32 + 1}},
	} {
		if a, err := New(c); err == nil || a != nil || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: %v, %v", name, a, err)
		}
	}
	good.Name, good.AuthSecret = strings.Repeat("n", 32), "s3cret-8"
	if _, err := New(Config{View: view, Engine: engine, Users: []User{good}}); err != nil {
		t.Error(err)
	}
}

func TestNewEngine(t *testing.T) {
	start := time.Date(2026, 1, 2, 0, 0, 5, 999, time.UTC)
	long := strings.Repeat("n", 28)
	for name, want := range map[string]string{
		"pdu-1":                 "80007ed904 7064752d31",
		strings.Repeat("n", 27): "80007ed904" + strings.Repeat("6e", 27),
	} {
		e := NewEngine(name, start)
		if !bytes.Equal(e.ID, fromHex(want)) || e.Boots != 86405 {
			t.Errorf("%s: %x, %d", name, e.ID, e.Boots)
		}
	}
	e, f := NewEngine(long, start), NewEngine(long+"x", start)
	if len(e.ID) != 32 || e.ID[4] != 5 || bytes.Equal(e.ID, f.ID) {
		t.Errorf("long names: %x and %x", e.ID, f.ID)
	}
	for when, want := range map[time.Time]uint32{
		time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC): 1, time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC): math.MaxInt32,
	} {
		if e := NewEngine("p", when); e.Boots != want {
			t.Errorf("%s: %d boots", when, e.Boots)
		}
	}
}

// Whatever arrives, the answer is nil or a message of version 3 within the limit. A digest is not found by chance, so each
// input is also tried with the digest that the user it names would have given it, which reaches what lies behind.
func FuzzSecured(f *testing.F) {
	a, _ := secureAgent(f, wide(40, 20).view, SHA256)
	for _, name := range []string{"operator", "signer", "anyone"} {
		c := login(f, a, SHA256, name)
		for _, p := range []pdu{
			getRows(), setRow(),
			{kind: pduBulk, status: 1, index: math.MaxInt32, bindings: asks(OID{1, 3}, OID{1, 3, 2})},
		} {
			f.Add(c.message(p))
		}
		c.time, c.maxSize = 0, 484
		f.Add(c.message(getRows()))
		c.engine = nil
		f.Add(c.message(pdu{kind: pduGet}))
	}
	for _, r := range recorded {
		f.Add(fromHex(r.wire))
	}
	check := func(t *testing.T, b []byte) {
		answer := a.Answer(b)
		if answer == nil {
			return
		}
		m, err := decodeSecured(answer)
		if isVersion3(b) && (err != nil || len(answer) > defaultMaxAnswer || m.flags&flagReportable != 0) {
			t.Errorf("%x answered with %d bytes %x: %v", b, len(answer), answer, err)
		}
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		check(t, b)
		signed := bytes.Clone(b)
		m, err := decodeSecured(signed)
		if err != nil {
			return
		}
		if u := a.users[string(m.user)]; u != nil && u.hash != nil && len(m.proof) == u.digest {
			clear(m.proof)
			copy(m.proof, u.sign(signed))
			check(t, signed)
		}
	})
}
