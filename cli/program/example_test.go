// SPDX-License-Identifier: BSD-3-Clause

package program_test

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
)

func Example() {
	greet := &cobra.Command{
		Use:   "greet NAME",
		Short: "Greet somebody",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return exitcode.Usagef("it takes one name, not %d", len(args))
			}
			fmt.Fprintln(cmd.OutOrStdout(), "hello,", args[0])
			return nil
		},
	}
	root := program.New("greeter", "Greet people", "Greeter greets people.", greet)
	// A main function is os.Exit(program.Main(root, stamped)).
	for _, line := range [][]string{{"greet", "Ada"}, {"greet"}} {
		code := program.Run(context.Background(), root, line, os.Stdout, os.Stdout)
		fmt.Println("exit code", int(code))
	}
	// Output:
	// hello, Ada
	// exit code 0
	// greeter greet: it takes one name, not 0
	// exit code 2
}
