// SPDX-License-Identifier: BSD-3-Clause

package sealedtest_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/sineferro/libhootl/files/sealed"
	"github.com/sineferro/libhootl/files/sealed/sealedtest"
)

var kept = sealed.Format{Program: "lamp", Kind: "Kept", Version: 1, Most: 1 << 20}

type lamp struct {
	On    bool      `json:"on"`
	Since time.Time `json:"since"`
	timer *time.Timer
}

// A form that is in testdata of its package fails the test once a member of lamp is another and the version is not.
func TestSavedForm(t *testing.T) {
	_ = lamp{}.timer
	sealedtest.JSON[lamp](t, "testdata/kept.txt", kept.Version, map[string]string{
		"sealedtest_test.lamp.timer": "it is made anew of the time",
	})
}

// told prints what a test is told.
type told struct{ testing.TB }

func (told) Helper()                   {}
func (told) Name() string              { return "TestSavedForm" }
func (told) Errorf(f string, a ...any) { fmt.Printf(f+"\n", a...) }

func Example() {
	type lamp struct {
		On    string    `json:"on"` // was a bool
		Since time.Time `json:"since"`
	}
	var t told // which is the *testing.T of a test
	sealedtest.JSON[lamp](t, "testdata/kept.txt", kept.Version, nil)
	// Output:
	// what is saved has changed, and its version has not:
	//   - .on bool
	//   + .on string
	// Change the version, and then run in this package: go test -run '^TestSavedForm$' . -update
}
