// SPDX-License-Identifier: BSD-3-Clause

// Package credential removes known secrets from what a program writes. A secret is replaced by a redaction such as <redacted:12>,
// which tells its length.
//
//   - Scrub removes secrets from a text or a stream, as the usual encoders write them, such as base64 or the escapes of JSON.
//   - Common does the same for a secret that is a short or common word. It replaces the secret only where it is a whole word.
//   - Key recognizes the secrets of an earlier run, of which the program kept only the Digest.
//   - RedactHeader redacts an HTTP header if it holds a credential, or the login of a URL. Secrets returns the
//     credentials in a header.
//   - Find of Scrub and of Common gives the places of the secrets, for a program that writes something else there. PrivateKeys
//     finds private keys that nobody gave it.
//   - Named tells from the name of a member, a form field or a header whether it holds a credential.
//
// The work for a text hardly grows with the number of secrets, unless many of them start with the same three bytes. The memory
// does, by up to some 200 bytes for each byte of a secret.
//
// Tests that make many keys import package credentialtest, which makes keys cheap and counts the work.
package credential
