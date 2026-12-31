// SPDX-License-Identifier: BSD-3-Clause

// Command release does what a project needs to release a program that is written in Go: it checks what was built, and prints the
// licences of what is in it. A project names it as a tool in go.mod and runs it with go tool release. The guide
// docs/guides/release.md says what else the project sets up.
package main

import (
	"errors"
	"io/fs"
	"os"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/internal/release"
)

func main() { os.Exit(program.Main(root(), "")) }

func root() *cobra.Command {
	c := program.New("release", "Check and describe a program for its release",
		"Release does what a project needs to release a program that is written in Go.", check(), licenses())
	c.PersistentPreRunE = program.NoneEmpty
	return c
}

func check() *cobra.Command {
	var list string
	c := &cobra.Command{
		Use:   "check PROGRAM VERSION",
		Short: "Check a program that was built for a release",
		Long: `Check fails unless the program was built without build tags and without cgo, links exactly the modules of a
list, each from a release, and has the version in it. If the program is for this computer, check runs it with
--version. The first line that it prints has to be the version.`,
		Args: cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			return found(release.Check(c.Context(), args[0], args[1], list))
		},
	}
	c.Flags().StringVar(&list, "modules", "scripts/release-modules.txt",
		"the modules that the program links, one path per line")
	return program.Exits(c, program.Exit{Code: exitcode.Findings, Text: "the program may not be released"})
}

func licenses() *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "licenses PACKAGE",
		Short: "Print the licences of everything that a program is built from",
		Long: `Licenses prints the licences and notices of the program's own module, of every module that it links, and of Go.
It finds those of a module at its root, and beside the packages and the embedded files that the program takes from it.
The build is that of the environment, such as GOOS and GOARCH. The variable GO names another go command.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			text, err := release.Licenses(c.Context(), goCommand(), dir, args[0])
			if err != nil {
				return found(err)
			}
			_, err = c.OutOrStdout().Write(text)
			return err
		},
	}
	c.Flags().StringVar(&dir, "dir", ".", "a directory of the package's module, if that is another than the one here")
	return program.Exits(c, program.Exit{Code: exitcode.Findings, Text: "a licence is missing, or Go does not know the package"})
}

func goCommand() string {
	if name := os.Getenv("GO"); name != "" {
		return name
	}
	return "go"
}

// found tells a file that the user named wrongly from what the command found.
func found(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return exitcode.Usage.Of(err)
	}
	return exitcode.Findings.Of(err)
}
