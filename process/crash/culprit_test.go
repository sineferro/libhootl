// SPDX-License-Identifier: BSD-3-Clause

package crash

import "testing"

func TestCulprit(t *testing.T) {
	own := Frame{Package: "github.com/a/b", Function: "(*T).post", File: "b.go", Line: 1}
	main := Frame{Package: "main", Function: "run", File: "main.go", Line: 2}
	builtin := Frame{Function: "panic", File: "panic.go", Line: 3}
	std := Frame{Package: "net/http", Function: "Get", File: "client.go", Line: 4}
	vendored := Frame{Package: "vendor/golang.org/x/net/dns", Function: "Parse", File: "message.go", Line: 5}
	for name, c := range map[string]struct {
		frames []Frame
		want   Frame
		none   bool
	}{
		"none":              {none: true},
		"first of a module": {frames: []Frame{builtin, std, vendored, own, main}, want: own},
		"of a command":      {frames: []Frame{std, main, own}, want: main},
		"all of Go":         {frames: []Frame{builtin, vendored, std}, want: std},
	} {
		if got, is := Culprit(c.frames); is == c.none || got != c.want {
			t.Errorf("%s: %+v, %t", name, got, is)
		}
	}
}
