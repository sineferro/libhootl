// SPDX-License-Identifier: BSD-3-Clause

package tlsfiles_test

import (
	"crypto/tls"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/net/tlsfiles"
)

// A server takes up a certificate that was renewed at its next connection.
func Example() {
	config, err := tlsfiles.Server(tlsfiles.Files{Cert: "tls.crt", Key: "tls.key"}, clock.Real(),
		func(err error) { fmt.Fprintln(os.Stderr, "the certificate stays as it was:", err) })
	if err != nil {
		fmt.Println(err)
		return
	}
	l, err := tls.Listen("tcp", ":8443", config)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println((&http.Server{Handler: http.NotFoundHandler(), ReadHeaderTimeout: 10 * time.Second}).Serve(l))
}
