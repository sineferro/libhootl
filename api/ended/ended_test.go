// SPDX-License-Identifier: BSD-3-Clause

package ended

import (
	"encoding/json/v2"
	"reflect"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock/duration"
)

// The body is read by another program, which may be of another release: its members keep their names.
func TestBody(t *testing.T) {
	began := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	code := 0
	for text, body := range map[string]Ended{
		`{"id":"a1","program":"lamp","version":"v1.2.3","reason":"crashed","code":2,"error":"panic: x","stack":"s",` +
			`"memoryKills":1,"began":"2030-01-02T03:04:05Z","at":"2030-01-02T03:05:05Z","ran":"1m"}`: {ID: "a1",
			Program: "lamp", Version: "v1.2.3", Reason: Crashed, Code: new(2), Error: "panic: x", Stack: "s", MemoryKills: 1,
			Began: began, At: began.Add(time.Minute), Ran: duration.Of(time.Minute)},
		// A code of 0 is told, and an end without a code has none.
		`{"id":"","program":"","version":"","reason":"done","code":0,"began":"2030-01-02T03:04:05Z",` +
			`"at":"2030-01-02T03:04:05Z","ran":"0s"}`: {Reason: Done, Code: &code, Began: began, At: began},
		`{"id":"","program":"","version":"","reason":"killed","began":"2030-01-02T03:04:05Z",` +
			`"at":"2030-01-02T03:04:05Z","ran":"0s"}`: {Reason: Killed, Began: began, At: began},
	} {
		got, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		var again Ended
		if err := json.Unmarshal([]byte(text), &again); err != nil || !reflect.DeepEqual(again, body) {
			t.Errorf("%s is read as %+v, %v", text, again, err)
		}
		if want := sorted(t, []byte(text)); sorted(t, got) != want {
			t.Errorf("the body is\n%s\nwant\n%s", got, want)
		}
	}
}

func sorted(t *testing.T, text []byte) string {
	var v any
	if err := json.Unmarshal(text, &v); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
