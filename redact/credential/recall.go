// SPDX-License-Identifier: BSD-3-Clause

package credential

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"html"
	"net/url"
	"slices"
	"strings"
	"sync"

	"golang.org/x/crypto/scrypt"

	"github.com/sineferro/libhootl/redact/credential/internal/hook"
)

// Key recognizes the secrets of an earlier run, of which the program kept only the digests. The key is derived from a password,
// which the program must be given again, and a salt, which it kept.
type Key struct{ mac func() []byte }

// Digest identifies a secret under a Key, by its length and a MAC. Somebody who has the digest but not the secret cannot use it
// to test a guess at the password.
//
// Programs store digests and compare them in a later run. So the way in which a Key makes a digest must never change, unless a
// version is stored with it.
type Digest struct {
	Len int
	MAC [16]byte
}

// NewKey returns the key for a password and a salt. Deriving the key is slow on purpose, so that guessing the password is
// expensive. It happens once, at the first use of the key or in Make.
func NewKey(password string, salt []byte) Key {
	salt = bytes.Clone(salt)
	return Key{mac: sync.OnceValue(func() []byte {
		if hook.Stretched != nil {
			hook.Stretched()
		}
		k, err := scrypt.Key([]byte(password), salt, hook.N, 8, 1, 32)
		if err != nil {
			panic(err) // only parameters out of scrypt's range fail, and these are fixed within it
		}
		return k
	})}
}

// Make derives the key now. Call it to pay the cost at a time of your choice, and not at the first use.
func (k Key) Make() { k.mac() }

// Digest returns the digest of v under k. One is enough for a secret: Recall reads the forms that a secret may be written in.
func (k Key) Digest(v string) Digest {
	return Digest{Len: len(v), MAC: k.sum(v)}
}

func (k Key) sum(v string) [16]byte {
	m := hmac.New(sha256.New, k.mac())
	m.Write([]byte(v))
	return [16]byte(m.Sum(nil))
}

// Matches reports whether d is the digest of v under k.
func (k Key) Matches(d Digest, v string) bool {
	sum := k.sum(v)
	return len(v) == d.Len && hmac.Equal(d.MAC[:], sum[:])
}

// Recall gives s the digests ds, made under k, of secrets that the program no longer has.
//
// A digest is of the exact bytes of a secret. So s can recognize the secret only in a text that holds nothing else: the whole
// value of a JSON string, or what is passed to RecallValue. The secret may stand there as it is, with the escapes of JSON, HTML
// or a URL, in hex or in base64, and in two of these, one within the other. The escapes of the JSON string itself do not count.
// Line ends count: a private key with other line ends than it had is not found, as it is if Add was given it.
//
// It does not recognize a secret beside other text, such as the password in a URL or in the base64 of user:password: a digest
// cannot find a part. Nor does it read the escapes of a programming language, or more than two forms.
//
// Once s has recognized a secret, it replaces it everywhere, as if Add had been called. The text before that place has already
// gone by then. A stream therefore ends with ErrAgain, and FirstPass.Again does the rest. String does both by itself.
func (s *Scrub) Recall(k Key, ds []Digest) {
	s.key = k
	if s.recalled == nil {
		s.recalled = map[int][][16]byte{}
	}
	for _, d := range ds {
		if d.Len > 0 {
			k.Make()
			s.recalled[d.Len] = append(s.recalled[d.Len], d.MAC)
			s.longest = max(s.longest, maxWritten*d.Len+2)
		}
	}
}

// RecallValue adds the secret that v holds, and nothing else, to those of s if Recall was given its digest.
func (s *Scrub) RecallValue(v string) { s.match(v, v) }

// match adds the secret that v holds whole, if its digest was recalled, and says whether it did. The body has v as raw.
func (s *Scrub) match(v, raw string) bool {
	if !s.mayRecall(len(raw)) {
		return false
	}
	found := false
	for _, secret := range readings(v) {
		macs := s.recalled[len(secret)]
		if len(macs) == 0 {
			continue
		}
		j := slices.Index(macs, s.key.sum(secret))
		if j < 0 {
			continue
		}
		if macs = slices.Delete(macs, j, j+1); len(macs) == 0 {
			delete(s.recalled, len(secret))
		} else {
			s.recalled[len(secret)] = macs
		}
		found = true
		had := len(s.forms.texts)
		s.Add(secret)
		if ends, _ := s.forms.at([]byte(raw), &walk{}); !slices.Contains(ends, len(raw)) {
			s.forms.add(raw, exact) // in a form that only a reader knows
			s.longest = max(s.longest, s.forms.longest)
		}
		for k := had; k < len(s.forms.texts); k++ {
			s.forms.texts[k].wild = true
			s.wild = append(s.wild, s.forms.depths(k)...)
		}
		s.wildest = max(s.wildest, s.forms.longest)
	}
	return found
}

// readings are v and what v may be a form of, up to two forms deep.
func readings(v string) []string {
	out := []string{v}
	from := 0
	for range 2 {
		upto := len(out)
		for _, v := range out[from:upto] {
			for _, decode := range decoders {
				read(len(v))
				if r, ok := decode(v); ok && !slices.Contains(out, r) {
					out = append(out, r)
				}
			}
		}
		from = upto
	}
	return out
}

const (
	letters   = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	hexDigits = "0123456789abcdefABCDEF"
)

var decoders = []func(string) (string, bool){
	func(v string) (string, bool) { return unquoted(v), strings.Contains(v, `\`) },
	func(v string) (string, bool) { return html.UnescapeString(v), strings.Contains(v, "&") },
	func(v string) (string, bool) {
		if !strings.ContainsAny(v, "%+") {
			return "", false
		}
		r, err := url.QueryUnescape(v)
		return r, err == nil
	},
	func(v string) (string, bool) {
		if !strings.Contains(v, "%") {
			return "", false
		}
		r, err := url.PathUnescape(v)
		return r, err == nil
	},
	func(v string) (string, bool) {
		if strings.Trim(v, hexDigits) != "" { // most strings are neither this nor base64, and a look costs less than decoding
			return "", false
		}
		r, err := hex.DecodeString(v)
		return string(r), err == nil
	},
	func(v string) (string, bool) {
		if strings.Trim(v, letters+"0123456789+/-_=") != "" {
			return "", false
		}
		e := base64.RawStdEncoding
		if strings.ContainsAny(v, "-_") {
			e = base64.RawURLEncoding
		}
		r, err := e.DecodeString(strings.TrimRight(v, "="))
		return string(r), err == nil
	},
}

// unquoted is v without the escapes of JSON, or empty if it is no JSON.
func unquoted(v string) (out string) {
	_ = json.Unmarshal([]byte(`"`+v+`"`), &out)
	return out
}

// recall adds each secret that Recall was given the digest of and that a JSON string in b holds as its whole value. It
// takes each run of bytes between two quotes no backslash escapes as a string, the gaps between strings too: in
// JSON a gap holds a colon or a comma, so is no secret, and elsewhere one taken for a secret only redacts more.
func (s *Scrub) recall(b []byte, st *stream) {
	if len(s.recalled) == 0 || st.again {
		return
	}
	read(len(b))
	open := -1
	for i, c := range b {
		if c != '"' {
			continue
		}
		k := i
		for k > 0 && b[k-1] == '\\' {
			k--
		}
		if escapes := i - k; k == 0 && (escapes+st.slashes)%2 == 1 || k > 0 && escapes%2 == 1 {
			continue
		}
		if had := len(s.forms.texts); open >= 0 && s.recallString(b[open+1:i]) {
			if st.from == nil {
				st.from = map[int]int64{}
			}
			for k := had; k < len(s.forms.texts); k++ {
				st.from[k] = st.base + int64(open+1)
			}
		}
		open = i
	}
}

func (s *Scrub) recallString(raw []byte) bool {
	if !s.mayRecall(len(raw)) {
		return false
	}
	v := string(raw)
	if strings.Contains(v, `\`) {
		v = unquoted(v)
	}
	return s.match(v, string(raw))
}

// mayRecall says whether a string written in n bytes, escapes included, may hold a secret of a length recalled.
func (s *Scrub) mayRecall(n int) bool {
	for l := range s.recalled {
		if l <= n && maxWritten*l >= n {
			return true
		}
	}
	return false
}
