// SPDX-License-Identifier: BSD-3-Clause

package watch_test

import (
	"encoding/json/v2"
	"errors"
	"log"
	"net/http"
	"os"

	"github.com/sineferro/libhootl/api/ended"
	"github.com/sineferro/libhootl/process/watch"
)

var stamped string // set by: go build -ldflags "-X main.stamped=v1.2.3"

// The main function of a program that tells of its end where LAMP_TELL says.
func ExampleRun() {
	os.Exit(watch.Run("lamp", stamped, func() (int, error) {
		if err := errors.New("the work of the program"); err != nil {
			return 1, err
		}
		return 0, nil
	}))
}

// A server that takes the message.
func ExampleRun_server() {
	const token = "the token of LAMP_TELL_TOKEN"
	http.HandleFunc("POST /v0/ended", func(w http.ResponseWriter, r *http.Request) {
		var e ended.Ended
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if err := json.UnmarshalRead(http.MaxBytesReader(w, r.Body, 64<<10), &e); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		log.Printf("%s %s: %s %s", r.URL.Query().Get("enclosure"), e.Program, e.Reason, e.Error)
		w.WriteHeader(http.StatusNoContent)
	})
}
