// SPDX-License-Identifier: BSD-3-Clause

package credential

import "testing"

// Each reader takes its own words, and none another's.
func TestNamed(t *testing.T) {
	for _, c := range []struct {
		name                  string
		member, field, header bool
	}{
		{"RvPasswordValue", true, true, false},
		{"rvPASSWD1", true, true, false},
		{"IpmiPwdText", true, true, false},
		{"DiskPassphrases", true, true, false},
		{"SecretValue", true, true, false},
		{"SnmpCommunityName", true, true, false},
		{"X-Token-Id", true, true, true},
		{"BmcCredentials", true, false, false},
		{"AuthorizationText", true, false, true},
		{"WpaPskAscii", true, false, false},
		{"KeyId", false, true, false},
		{"X-Auth-Hint", false, false, true},
		{"Set-Cookie2", false, false, true},
		{"SessionId", false, false, true},
		{"PASS", true, true, false},
		{"Passage", false, false, false},
		{"Name", false, false, false},
		{"", false, false, false},
	} {
		if m, f, h := Named(Member, c.name), Named(Field, c.name), Named(HeaderName, c.name); m != c.member || f != c.field ||
			h != c.header {
			t.Errorf("%q reads as a credential's to a member %v, a field %v, a header %v; want %v, %v, %v", c.name, m, f, h,
				c.member, c.field, c.header)
		}
	}
}

// The properties that DMTF says are null in every answer hold secrets, and a broken device may send them all the same. EABKeyId
// is the exception: it is null too, but it is a name, which a client sends in the clear.
func TestNamedWriteOnly(t *testing.T) {
	for _, name := range []string{"AuthenticationKey", "CHAPPassword", "ChallengePassword", "ClientSecret", "CommunityString",
		"EABKey", "EncryptionKey", "InitiatorCHAPPassword", "KerberosKeytab", "LocalDHCHAPAuthSecret", "Password",
		"PeerDHCHAPAuthSecret", "SecretKey", "TargetCHAPPassword", "Token", "TrapCommunity"} {
		if !Named(Member, name) || !Named(Field, name) {
			t.Errorf("%s is not taken for a credential", name)
		}
	}
	if Named(Member, "EABKeyId") {
		t.Error("EABKeyId is taken for a credential")
	}
}

func TestNamedKeys(t *testing.T) {
	for _, name := range []string{"PrivateKey", "private_key", "SSHPrivateKey", "PrivateKeyPem", "PrivateKeyString", "ApiKey",
		"api-key", "API Key", "ApiKeys", "ApiKeyValue", "AccessKey", "AccessKey1", "PreSharedKey", "pre-shared-key", "PrivacyKey",
		"SnmpAuthKey", "snmp.privkey", "SymmetricKey", "DecryptionKey", "MasterKey", "RecoveryKey", "SessionKey"} {
		if !Named(Member, name) {
			t.Errorf("%s is not taken for a credential", name)
		}
	}
	if Named(HeaderName, "PrivateKey") {
		t.Error("the name of a member is taken for a header's")
	}
	for _, name := range []string{"Key", "Keys", "KeyId", "KeyType", "KeyString", "KeyChain", "KeyManagement", "PublicKey",
		"PublicKeyPem", "PublicIdentitySSHKey", "PresentedPublicHostKey", "HostKeyId", "OAuthServiceSigningKeys", "LicenseKey",
		"SSHKeyAttribute", "RegisteredKeys", "AccessKeyId", "AccessKeyViolations", "AuthenticationKeySet", "EncryptionKeySet",
		"KerberosKeytabSet", "LocalEncryptionKeyIdentifier", "HotKeySequenceDisplay", "UefiKeywordName", "KeyboardLayout",
		"Monkey"} {
		if Named(Member, name) {
			t.Errorf("%s is taken for a credential", name)
		}
	}
}

// Named is asked about every member of large documents.
func TestNamedIsCheap(t *testing.T) {
	if n := testing.AllocsPerRun(100, func() { Named(Member, "Serial_Number.2") }); n > 4 {
		t.Errorf("%v allocations for one name", n)
	}
}
