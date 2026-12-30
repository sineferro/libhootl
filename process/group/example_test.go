// SPDX-License-Identifier: BSD-3-Clause

package group_test

import (
	"fmt"
	"os"
	"os/exec"

	"github.com/sineferro/libhootl/process/group"
)

func Example() {
	cmd := exec.Command("sh", "-c", "sleep 1000 & echo started; wait")
	r, w, err := os.Pipe()
	if err != nil {
		panic(err)
	}
	defer r.Close()
	cmd.Stdout = w
	g, err := group.Start(cmd, group.Killed)
	w.Close()
	if err != nil {
		panic(err)
	}
	var said string
	_, err = fmt.Fscan(r, &said)
	g.Kill()
	fmt.Println(said, err, g.Wait())
	// Output: started <nil> signal: killed
}
