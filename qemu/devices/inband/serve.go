// SPDX-License-Identifier: BSD-3-Clause

package inband

import (
	"errors"
	"io"

	"github.com/sineferro/libhootl/ipmi"
	"github.com/sineferro/libhootl/qemu/devices/inband/internal/extern"
)

// Serve makes the program the controller behind conn, a connection to the socket of a QEMU device ipmi-bmc-extern, and closes
// conn at the end. It calls answer with each request of the guest, one at a time, and sends what it returns. QEMU answers the
// guest itself with a timeout after 4 seconds, so answer should be done before.
//
// QEMU takes at most 297 bytes of data, and over an SMBus the guest gets at most 252 of them. Serve sends a longer answer all the
// same. The guest then gets the completion code C6h at once, which says that data was cut off: with the first 252 bytes over an
// SMBus, and past 297 bytes with none.
//
// QEMU's own commands to the controller, as of a reset, and frames that are broken get no answer. Serve returns nil when the
// connection ends between two frames, and an error otherwise. To end it, close conn.
func Serve(conn io.ReadWriteCloser, answer func(ipmi.Request) ipmi.Answer) error {
	defer conn.Close()
	frames := extern.NewReader(conn)
	for {
		f, err := frames.Next()
		switch {
		case errors.Is(err, extern.ErrFrame) || errors.Is(err, extern.ErrTooLong):
			continue
		case err == io.EOF:
			return nil
		case err != nil:
			return err
		case f.Command:
			continue
		}
		m, err := extern.Parse(f.Data)
		if err != nil {
			continue
		}
		r, err := ipmi.ParseRequest(m.Body)
		if err != nil {
			continue
		}
		m.Body = r.AnswerBytes(answer(r))
		if _, err := conn.Write(extern.Append(nil, m.Frame())); err != nil {
			return err
		}
	}
}
