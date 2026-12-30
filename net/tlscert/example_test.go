// SPDX-License-Identifier: BSD-3-Clause

package tlscert_test

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"time"

	"github.com/sineferro/libhootl/net/tlscert"
)

func ExampleSelfSigned() {
	from := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	cert, err := tlscert.SelfSigned(x509.Certificate{
		Subject: pkix.Name{CommonName: "bmc"}, DNSNames: []string{"bmc.example"},
		NotBefore: from, NotAfter: from.AddDate(1, 0, 0),
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	// It is ready for tls.Config.Certificates.
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(leaf.Subject, leaf.VerifyHostname("bmc.example"))
	// Output:
	// CN=bmc <nil>
}
