// SPDX-License-Identifier: BSD-3-Clause

package httpserver

import (
	"io"
	"log/slog"
	"net"
	"strings"
	"syscall"
)

const maxReason = 300 // bytes, because the reason may quote a client's certificate

// failures passes on what net/http logs. Net/http writes a line for each TLS handshake that fails, so a port scan or a client
// that retries would fill the log. Clients that only connect and leave are not logged, and the same failure of the same client
// is logged once in a row.
type failures struct {
	log  *slog.Logger
	last string // guarded by the lock of the log.Logger that writes here
}

func (f *failures) Write(line []byte) (int, error) {
	text, is := strings.CutPrefix(strings.TrimSpace(string(line)), "http: TLS handshake error from ")
	if !is {
		f.log.Error("the HTTP server reports a failure", "error", text)
		return len(line), nil
	}
	client, reason, _ := strings.Cut(text, ": ")
	if reason == io.EOF.Error() || strings.HasSuffix(reason, syscall.ECONNRESET.Error()) {
		return len(line), nil
	}
	if host, _, err := net.SplitHostPort(client); err == nil {
		client = host
	}
	reason = strings.ToValidUTF8(reason[:min(len(reason), maxReason)], "")
	if now := client + " " + reason; now != f.last {
		f.last = now
		f.log.Warn("a TLS handshake failed", "client", client, "error", reason)
	}
	return len(line), nil
}
