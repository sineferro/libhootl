// SPDX-License-Identifier: BSD-3-Clause

package await_test

import (
	"log/slog"
	"testing"

	"github.com/sineferro/libhootl/testing/await"
)

func serve(log *slog.Logger, stop <-chan struct{}) error {
	log.Info("it listens", "at", "127.0.0.1:80")
	<-stop
	return nil
}

func Example() {
	_ = func(t *testing.T) {
		var log await.Output
		stop, ended := make(chan struct{}), make(chan error, 1)
		go func() { ended <- serve(slog.New(slog.NewTextHandler(&log, nil)), stop) }()
		log.Await(t, "at=127.0.0.1:80")
		close(stop)
		if err := await.Within(t, ended, "the end of the server"); err != nil {
			t.Error(err)
		}
	}
	// Output:
}
