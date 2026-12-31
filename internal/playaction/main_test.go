// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The end of the job and nested actions are tested by scripts/test-run-release.sh, which has the node for that.
func TestComposite(t *testing.T) {
	const outer = `
inputs: {colour: {default: red}, size: {}}
outputs:
  said: {value: "${{ steps.first.outputs.said }}"}
  late: {value: "${{ steps.last.outputs.late }}"}
runs:
  using: composite
  steps:
    - {id: first, shell: bash, run: 'echo "said=$COLOUR $SIZE ${INPUT_COLOUR-none} $GITHUB_ACTION_PATH" >> "$GITHUB_OUTPUT"',
       env: {COLOUR: "${{ inputs.colour }}", SIZE: "${{ inputs.size }}"}}
    - {shell: bash, run: STEP}
    - {id: last, shell: bash, run: 'echo late=yes >> "$GITHUB_OUTPUT"'}
`
	for _, test := range []struct{ name, step, input, late, fails string }{
		{"every step runs", "'true'", "size=big", "yes", ""},
		{"a step that fails ends the action", "'false'", "size=big", "", "exit status 1"},
		{"an input that is not there", "'true'", "shape=round", "", "has no input shape"},
		{"an expression that is not known", `"echo ${{ github.action_ref }}"`, "size=big", "", "}} is not known"},
		{"a condition", "'true', if: always()", "size=big", "", "has an if"},
	} {
		t.Run(test.name, func(t *testing.T) {
			work := t.TempDir()
			t.Setenv("RUNNER_TEMP", filepath.Join(work, "_temp"))
			t.Setenv("GITHUB_WORKSPACE", work)
			text := strings.Replace(outer, "STEP", test.step, 1)
			if err := os.WriteFile(filepath.Join(work, "action.yml"), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			record := filepath.Join(work, "record")
			err := run([]string{"start", record, work, test.input})
			if (err == nil) != (test.fails == "") || err != nil && !strings.Contains(err.Error(), test.fails) {
				t.Fatalf("it ended with %v, and not %q", err, test.fails)
			}
			if test.fails != "" && test.fails != "exit status 1" {
				return
			}
			got, err := os.ReadFile(record + ".out")
			want := "late=" + test.late + "\nsaid=red big none " + work + "\n"
			if err != nil || string(got) != want {
				t.Errorf("the outputs are %q, %v, and not %q", got, err, want)
			}
		})
	}
}
