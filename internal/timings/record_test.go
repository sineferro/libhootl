// SPDX-License-Identifier: BSD-3-Clause

package timings

import (
	"bytes"
	"strings"
	"testing"
)

func TestRecord(t *testing.T) {
	long := strings.Repeat("y", maxLine+10)
	for name, c := range map[string]struct{ in, want string }{
		"only what go test without -json shows": {
			in: stream("0 start p", "0 run p TestA", "0 output p TestA === RUN   TestA", "0 output p TestA     log of a pass",
				"0 pass p TestA 0", "0 output p - PASS", "0 output p - ok  \tp\t0.1s", "0 pass p - 0"),
			want: "ok  \tp\t0.1s\n",
		},
		"all of a test that failed": {
			in: stream("0 run p TestA", "0 output p TestA === RUN   TestA", "0 output p TestA     a_test.go:1: no",
				"0 output p TestA --- FAIL: TestA (0.00s)", "0 fail p TestA 0", "0 output p - FAIL", "0 fail p - 0"),
			want: "    a_test.go:1: no\n--- FAIL: TestA (0.00s)\nFAIL\n",
		},
		"all of tests without an end": {
			in: stream("0 run p TestB", "0 output p TestB b says", "0 run p TestA", "0 output p TestA panic: boom",
				"0 fail p - 0"),
			want: "panic: boom\nb says\n",
		},
		"output that stops": {
			in:   stream("0 run p TestA", "0 output p TestA so far"),
			want: "so far\n",
		},
		"a build that failed, and lines that are no events": {
			in: "go: downloading x\n" + `{"Action":"build-output","ImportPath":"p","Output":"p.go:1: bad\n"}` + "\n" +
				long + "\n",
			want: "go: downloading x\np.go:1: bad\n" + long + "\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var file, out bytes.Buffer
			if err := Record(strings.NewReader(c.in), &file, &out); err != nil {
				t.Fatal(err)
			}
			if file.String() != c.in {
				t.Errorf("the file has %d bytes of %d", file.Len(), len(c.in))
			}
			if out.String() != c.want {
				t.Errorf("shown:\n%.300q\nwant\n%.300q", out.String(), c.want)
			}
		})
	}
}

// What a test may hold back is bounded. Past that it is shown at once.
func TestRecordHoldsLittle(t *testing.T) {
	line := "0 output p TestA " + strings.Repeat("z", 100_000)
	steps := []string{"0 run p TestA"}
	for range maxHeld/100_000 + 2 {
		steps = append(steps, line)
	}
	var out bytes.Buffer
	if err := Record(strings.NewReader(stream(steps...)+stream("0 pass p TestA 0")), &bytes.Buffer{}, &out); err != nil {
		t.Fatal(err)
	}
	if out.Len() < maxHeld {
		t.Errorf("shown: %d bytes", out.Len())
	}
}
