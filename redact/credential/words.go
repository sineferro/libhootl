// SPDX-License-Identifier: BSD-3-Clause

package credential

import (
	"slices"
	"strings"
)

// Place is where a name stands. Named looks for other words in each, as the same word may mean a credential in one place and
// something harmless in another.
type Place uint8

// The places.
const (
	Member     Place = 1 << iota // a member in the body of an answer
	Field                        // a member or a form field in the body of a request
	HeaderName                   // a header
)

// words are the words that make a name a credential's, and the places where they do.
var words = []struct {
	word string
	in   Place
}{
	{"password", Member | Field},
	{"passwd", Member | Field},
	{"pwd", Member | Field},
	{"passphrase", Member | Field},
	{"secret", Member | Field},
	{"community", Member | Field},
	{"token", Member | Field | HeaderName},
	{"credential", Member},
	{"authorization", Member},
	{"psk", Member},
	{"key", Field},
	{"auth", HeaderName},
	{"cookie", HeaderName},
	{"session", HeaderName},
}

// secretKeys are the names of keys that are secret. A name counts if it ends in one of them, as in SnmpEncryptionKey. In the
// middle of a name they say nothing: AuthenticationKeySet is a flag, and AccessKeyId is no secret.
var secretKeys = []string{"authenticationkey", "authkey", "privacykey", "encryptionkey", "decryptionkey", "symmetrickey",
	"masterkey", "recoverykey", "sessionkey", "sharedkey", "privatekey", "privkey", "accesskey", "apikey", "eabkey", "keytab"}

// keyEnds are what may follow a name of secretKeys without changing what it means.
var keyEnds = []string{"", "s", "pem", "string", "value"}

// Named reports whether name looks like that of a credential, such as password or sessionToken. Case does not matter. "pass"
// counts only as the whole name of a member or a field, because it is part of many other words.
//
// Every word "key" counts in a Field. In a Member only the names of secret keys count, such as PrivateKey, api_key or
// EncryptionKey2. Names such as Key, KeyType, PublicKey, SigningKey and LicenseKey do not: they often stand for something public.
func Named(in Place, name string) bool {
	n := strings.ToLower(name)
	if n == "pass" && in != HeaderName {
		return true
	}
	for _, w := range words {
		if w.in&in != 0 && strings.Contains(n, w.word) {
			return true
		}
	}
	return in&Member != 0 && secretKey(n)
}

// joined takes out what may stand between the words of a name.
var joined = strings.NewReplacer("_", "", "-", "", ".", "", " ", "")

func secretKey(name string) bool {
	name = strings.TrimRight(joined.Replace(name), "0123456789")
	return slices.ContainsFunc(keyEnds, func(end string) bool {
		rest, is := strings.CutSuffix(name, end)
		return is && slices.ContainsFunc(secretKeys, func(key string) bool { return strings.HasSuffix(rest, key) })
	})
}
