// SPDX-License-Identifier: BSD-3-Clause

// Package replace puts other values in place of the known ones of a machine in a text, such as a log, a path or the answer of an
// API, so that the text still reads as one: MAC addresses, serial numbers, names, IP addresses. Secrets it hides. Use it to share
// what a machine says without telling which machine it is.
//
// A Value says what to look for and what to write for it. New makes a Replacer of the values, and Text reads a text:
//
//   - A name or a serial number is found whatever its case, where no letter or digit touches it, also as a segment of a path or
//     a word in one. The same value becomes the same everywhere, so links still lead somewhere.
//   - A number of hardware and an IP address are found in every notation, and written back in the one that they were found in.
//     A GUID that was made from a known MAC address becomes the one made from its replacement.
//   - Escapes of URLs, JSON and HTML are undone for the search, a layer at a time, and written back.
//   - Text in base64 is read the same way and encoded again, also when it holds base64 itself.
//   - Where bytes are written as numbers, as in a hex dump, a value can only be hidden, as nobody knows what the bytes mean.
//   - The logins of URLs and the values of their queries are hidden, known or not, and so are private keys.
//
// What was written is not read again, and values that overlap are replaced together. A Found tells where a value stood, which
// it was and in what Form, and never quotes it. Form.Write writes any other value in that form, and Refill does so at all the
// places of a text, without a search and without the values that stood there first. A Value that becomes itself is found and
// changes nothing.
//
// A password that is an ordinary word, as admin is, cannot be told from the word. See Ordinary.
//
// A Replacer never changes, so many goroutines may use one. With gives a new one that knows more values.
package replace
