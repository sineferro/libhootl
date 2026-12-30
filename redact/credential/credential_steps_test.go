// SPDX-License-Identifier: BSD-3-Clause

package credential

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/iotest"

	"github.com/sineferro/libhootl/redact/credential/credentialtest"
	"github.com/sineferro/libhootl/redact/credential/internal/hook"
)

// TestChallengeLinear holds that reading a challenge reads bytes in step with its length: a reader that looked
// ahead from every token for the end of a redaction once read four times as much at twice the length.
func TestChallengeLinear(t *testing.T) {
	cost := func(v string) int64 {
		before := credentialtest.Steps()
		RedactChallenge("WWW-Authenticate", v)
		return credentialtest.Steps() - before
	}
	for _, unit := range []string{"a,", "a=b,", "a=\"<\",", "Basic x, "} {
		small, large := strings.Repeat(unit, 4<<10)+">", strings.Repeat(unit, 32<<10)+">"
		s, l := cost(small), cost(large)
		if s < int64(len(small)) || l > 9*s {
			t.Errorf("%q: %d bytes read for %d, %d for %d; want at least one per byte and no more than in step",
				unit, s, len(small), l, len(large))
		}
	}
}

// TestScrubLinear holds that the steps of a scrub grow in step with the body, however small the reads: twice the body is twice
// the work, and a byte at a time costs no more than twice what it costs read whole, as the read-ahead reads a byte again. The
// worst secrets are those that may start anew at every byte, and whose escapes may be read in several ways.
func TestScrubLinear(t *testing.T) {
	const body = 128 << 10
	for _, c := range []struct {
		unit   string
		secret int
		most   int64 // the steps a byte of the body may cost for each byte of the secret
	}{{"<", 48, 8}, {`\`, 12, 64}, {"&", 12, 16}, {"%25", 12, 16}, {"'\"", 12, 16}, {`\u0026amp;`, 12, 16}} {
		var s Scrub
		s.Add("fake-pass")
		s.Add(strings.Repeat(c.unit, c.secret/len(c.unit)))
		cost := func(r io.Reader) int64 {
			before := credentialtest.Steps()
			if _, err := io.Copy(io.Discard, s.Reader(r)); err != nil {
				t.Fatal(err)
			}
			return credentialtest.Steps() - before
		}
		v := strings.Repeat(c.unit, body/len(c.unit))
		whole, bytewise := cost(strings.NewReader(v)), cost(iotest.OneByteReader(strings.NewReader(v)))
		twice := cost(strings.NewReader(v + v))
		if whole < int64(len(v)) || bytewise > 2*whole || twice > 2*whole+whole/4 || whole > int64(len(v)*c.secret)*c.most {
			t.Errorf("%s: a body of %d bytes took %d steps whole, %d a byte at a time, and twice the body %d; want in step, "+
				"and at most %d a byte for each of the secret's %d", c.unit, len(v), whole, bytewise, twice, c.most, c.secret)
		}
	}
}

// TestRecallLinear holds that recalling digests costs a bounded number of steps a byte for each length they hold,
// however small the reads.
func TestRecallLinear(t *testing.T) {
	key := NewKey("fake-pass", []byte("salt"))
	var digests []Digest
	for i := range 8 {
		digests = append(digests, key.Digest(strings.Repeat(string(rune('a'+i)), 32)))
	}
	body := strings.Repeat("abcdefgh", (256<<10)/8)
	cost := func(r io.Reader) int64 {
		var s Scrub
		s.Recall(key, digests)
		before := credentialtest.Steps()
		if _, err := io.Copy(io.Discard, s.Reader(r)); err != nil {
			t.Fatal(err)
		}
		return credentialtest.Steps() - before
	}
	whole, bytewise := cost(strings.NewReader(body)), cost(iotest.OneByteReader(strings.NewReader(body)))
	if whole == 0 || bytewise > 4*whole {
		t.Errorf("read whole it took %d steps, a byte at a time %d; want both counted and in step", whole, bytewise)
	}
}

// TestAgainLinear holds that reading a body again grows in step with it however small the reads, by a bounded
// multiple of the recalled forms' nodes for each redaction, with a body all redactions of one byte each beside a
// byte a self-overlapping recalled form may start or end with: twice the body is twice the work.
func TestAgainLinear(t *testing.T) {
	key := NewKey("fake-pass", []byte("salt"))
	v := strings.Repeat("a", 256)
	var s Scrub
	s.Recall(key, []Digest{key.Digest(v)})
	s.RecallValue(v)
	forms := len(s.wild)
	cost := func(r io.Reader) int64 {
		before := credentialtest.Steps()
		if _, err := io.Copy(io.Discard, s.again(r, Whole)); err != nil {
			t.Fatal(err)
		}
		return credentialtest.Steps() - before
	}
	const unit = "<redacted:1>a"
	body := strings.Repeat(unit, (64<<10)/len(unit))
	marks := int64(len(body) / len(unit))
	whole, bytewise := cost(strings.NewReader(body)), cost(iotest.OneByteReader(strings.NewReader(body)))
	twice := cost(strings.NewReader(body + body))
	if whole < marks*int64(forms) || bytewise > 2*whole || twice > 2*whole+whole/8 || whole > 5*marks*int64(forms) {
		t.Errorf("%d redactions read again took %d steps whole, %d a byte at a time, and twice the body %d; want in "+
			"step, and from one to five times the recalled forms' %d nodes a redaction", marks, whole, bytewise, twice,
			forms)
	}
}

// A key is stretched when first needed, and once: a run that never needs it does not pay for it.
func TestKeyStretchedOnce(t *testing.T) {
	made := func(what string, want int64, f func()) {
		t.Helper()
		before := credentialtest.Keys()
		f()
		if n := credentialtest.Keys() - before; n != want {
			t.Errorf("%s stretched %d keys, want %d", what, n, want)
		}
	}
	var key Key
	var ds []Digest
	made("a new key", 0, func() { key = NewKey("fake-pass", []byte("salt")) })
	made("recalling nothing", 0, func() { new(Scrub).Recall(key, nil) })
	made("the first uses, at once", 1, func() {
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(key.Make)
		}
		wg.Wait()
		ds = []Digest{key.Digest("tokPlain4f8e2a0000")}
	})
	made("recalling digests", 1, func() { new(Scrub).Recall(NewKey("fake-pass", []byte("salt")), ds) })
}

// A key that cannot be made ends each use of it: a digest under no key would check a guess at the secret.
func TestKeyNotMade(t *testing.T) {
	defer func(n int) { hook.N = n }(hook.N)
	hook.N = 3 // no power of two, which scrypt refuses
	key := NewKey("fake-pass", []byte("salt"))
	for i := range 2 {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("use %d of a key that cannot be made gave a digest", i+1)
				}
			}()
			key.Digest("tokPlain4f8e2a0000")
		}()
	}
}

// TestScrubMany holds that the work for a byte hardly grows with the number of secrets, as most of them start with other
// bytes. That is so of the escapes too, of which many start alike.
func TestScrubMany(t *testing.T) {
	text := strings.Repeat("The fan at node 12 turned at 3010 rpm &amp; 10% more than p&0. ", 1<<10)
	cost := func(secrets int) int64 {
		var s Scrub
		for i := range secrets {
			s.Add(fmt.Sprintf("pW%06d&x/Q", i))
			s.Add(fmt.Sprintf("-W%06d&x/Q", i))
		}
		before := credentialtest.Steps()
		if got := s.String(text); got != text {
			t.Errorf("with %d secrets, a text without any changed", secrets)
		}
		steps := credentialtest.Steps() - before
		for _, v := range []string{"pW000000%26x/Q", "&amp;#45;W000000&amp;x/Q"} {
			if got, want := s.String("x"+v), "x"+Redaction(len(v)); got != want {
				t.Errorf("with %d secrets %q became %q", secrets, v, got)
			}
		}
		return steps
	}
	if few, many := cost(1), cost(500); many > 2*few {
		t.Errorf("2 secrets took %d steps, 1000 took %d; want no more than twice as many", few, many)
	}
}

// TestLongSecretsShareForms holds that a character has its forms once, wherever it stands. When each place in a secret had its
// own, a byte took up to 3 KiB of memory, and a secret may be a file.
func TestLongSecretsShareForms(t *testing.T) {
	for _, piece := range []string{"Ab3dEf9h", "\"&'/\\%+<", "\x00", "a line and its end.\n"} {
		held := func(times int) int {
			var s Scrub
			secret := strings.Repeat(piece, times)
			s.Add(secret)
			if got := s.String(secret); got != Redaction(len(secret)) {
				t.Errorf("%d times %q became %q", times, piece, got)
			}
			return len(s.forms.nodes)
		}
		if few, many := held(30), held(300); few == 0 || many > few {
			t.Errorf("%q has %d nodes 30 times and %d nodes 300 times", piece, few, many)
		}
	}
}
