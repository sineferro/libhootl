// SPDX-License-Identifier: BSD-3-Clause

// Package secret reads the files of tokens, keys and logins that somebody gives to a program. It refuses a file that others than
// its owner can read or write, with one exception: see Files. An error names the file and the line, and never quotes what is in
// the file.
package secret

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"

	"github.com/sineferro/libhootl/files/bounded"
	"github.com/sineferro/libhootl/files/wholefile"
)

const (
	// MinToken is the length of the shortest token.
	MinToken = 16
	// MaxTokens is the most tokens that Tokens takes from one file.
	MaxTokens = 64
	// MaxFile is the size in bytes of the longest file that Token, OwnToken and Tokens read.
	MaxFile = 64 << 10
)

var (
	// ErrOpen means that others than the owner of a file can read or write it.
	ErrOpen = errors.New("open to its group or others")
	// ErrToken means that a token is too short, or has a character that an HTTP header cannot hold.
	ErrToken = errors.New("a token has at least 16 characters, all of them printable ASCII and none a space")
	// ErrTokens means that a line of a file of tokens is wrong.
	ErrTokens = errors.New("wrong in the file of tokens")
)

// Files reads files of secrets. The zero value refuses a file that is open to others, with ErrOpen.
//
// The exception is a file that belongs to root and that its group can read, but not write. Files accepts it, because Kubernetes
// gives a Secret to a program of another user in this way. So the group of such a file has to be one that may know the secret.
type Files struct {
	// TakeOpen accepts a file that its group or others can read or write. Set it only where the operator asked for that.
	TakeOpen bool
}

// Check returns ErrOpen for a file that Files does not accept because it is open to others. It is for a file that another program
// will read: Read checks the same file that it reads. If the file is not there, the error is an fs.ErrNotExist. With TakeOpen,
// Check does not look at the file and returns nil.
func (f Files) Check(path string) error {
	if f.TakeOpen {
		return nil
	}
	is, err := os.Stat(path)
	if err != nil {
		return err
	}
	return closed(path, is)
}

func closed(path string, is fs.FileInfo) error {
	st, known := is.Sys().(*syscall.Stat_t)
	if known && ownersOnly(is.Mode(), st.Uid) {
		return nil
	}
	return fmt.Errorf("%s is %w: chmod 600", path, ErrOpen)
}

func ownersOnly(mode fs.FileMode, owner uint32) bool {
	others := mode.Perm() & 0o077
	return others == 0 || others == 0o040 && owner == 0
}

// Read returns what is in a regular file of at most most bytes. A longer file and one that is not regular, such as a pipe, are
// refused with the errors of files/bounded.
func (f Files) Read(path string, most int64) ([]byte, error) {
	file, err := bounded.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	is, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !f.TakeOpen {
		if err := closed(path, is); err != nil {
			return nil, err
		}
	}
	b, err := bounded.Read(file, most)
	if errors.Is(err, bounded.ErrTooLong) {
		return nil, fmt.Errorf("%s is %w", path, err)
	}
	return b, err
}

// CheckToken returns ErrToken if token cannot be a token.
func CheckToken(token string) error {
	if len(token) < MinToken || strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return ErrToken
	}
	return nil
}

// Token reads a file that holds one token. Blanks and line ends around the token are ignored.
func (f Files) Token(path string) (string, error) {
	b, err := f.Read(path, MaxFile)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(b))
	if err := CheckToken(token); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return token, nil
}

// OwnToken reads a file as Token does. If the file is not there, OwnToken first makes it, with a new random token. Several
// programs may call it at once: all of them get the same token.
func (f Files) OwnToken(path string) (string, error) {
	token, err := f.Token(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return token, err
	}
	err = wholefile.New(path, func(f *os.File) error { _, err := f.WriteString(rand.Text() + "\n"); return err })
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	return f.Token(path)
}

// Tokens reads a file with one token on each line. It skips blank lines and lines that start with #. It refuses a token that is
// in the file twice, and every token in not: pass there the tokens that already have another use.
func (f Files) Tokens(path string, not ...string) ([]string, error) {
	b, err := f.Read(path, MaxFile)
	if err != nil {
		return nil, err
	}
	var tokens []string
	n := 0
	for line := range bytes.Lines(b) {
		n++
		token := strings.TrimSpace(string(line))
		if token == "" || token[0] == '#' {
			continue
		}
		why := ""
		switch {
		case CheckToken(token) != nil:
			why = ErrToken.Error()
		case slices.Contains(not, token):
			why = "this token has another use"
		case slices.Contains(tokens, token):
			why = "an earlier line has this token"
		case len(tokens) == MaxTokens:
			why = fmt.Sprintf("there are more than %d", MaxTokens)
		}
		if why != "" {
			return nil, fmt.Errorf("%w %s: line %d: %s", ErrTokens, path, n, why)
		}
		tokens = append(tokens, token)
	}
	return tokens, nil
}
