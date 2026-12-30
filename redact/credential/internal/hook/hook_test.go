// SPDX-License-Identifier: BSD-3-Clause

package hook_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"testing"

	"golang.org/x/crypto/scrypt"

	"github.com/sineferro/libhootl/redact/credential"
	"github.com/sineferro/libhootl/redact/credential/internal/hook"
)

// A program that does not import credentialtest has the full cost and no hook. The test is here because the tests of credential
// do import it, which makes every key of their binary cheap.
func TestWithoutCredentialtest(t *testing.T) {
	const password, salt, secret = "fake-pass", "a salt of thirty-two bytes, or so", "tok-0123456789abcdef"
	key, err := scrypt.Key([]byte(password), []byte(salt), 1<<15, 8, 1, 32)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(secret))
	if got := credential.NewKey(password, []byte(salt)).Digest(secret); !hmac.Equal(got.MAC[:], mac.Sum(nil)[:len(got.MAC)]) {
		t.Error("the key is not scrypt's at N = 2^15, r = 8, p = 1")
	}
	if hook.Read != nil || hook.Stretched != nil {
		t.Error("a hook is set")
	}
}
