// SPDX-License-Identifier: BSD-3-Clause

// Package program is the frame of a command line that is built on Cobra. It gives a program exit codes, help that lists them, the
// version, shell completion, signal handling, and the pages of its command reference.
//
// Build the program with New, and end its main function with Main:
//
//	var stamped string // set by: go build -ldflags "-X main.stamped=v1.2.3"
//
//	func main() { os.Exit(program.Main(program.New("lamp", "Light a lamp", "Lamp lights a lamp.", on, off), stamped)) }
package program

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Code is an exit code. The codes below mean the same in every command. A program's own codes start at 10.
type Code int

// The codes of every command.
const (
	Done        Code = 0
	Findings    Code = 1 // the command finished, and found a problem in what it examined
	Usage       Code = 2 // the command line is wrong, or a file or an address that it names
	Unreachable Code = 3 // a server or a device did not answer
	Refused     Code = 4 // the command would break a safety rule
	Internal    Code = 5 // the program itself failed. An error without a code counts as this
)

type ended struct {
	code Code
	error
}

func (e *ended) Unwrap() error { return e.error }

// Of gives err the code c. An error that already has a code keeps it. Nil stays nil.
func (c Code) Of(err error) error {
	if _, has := errors.AsType[*ended](err); has || err == nil {
		return err
	}
	return &ended{c, err}
}

// Usagef returns an error with the code Usage, for a wrong command line.
func Usagef(format string, a ...any) error { return Usage.Of(fmt.Errorf(format, a...)) }

// CodeOf returns the code of err: Done for nil, and Internal for an error without a code.
func CodeOf(err error) Code {
	if e, has := errors.AsType[*ended](err); has {
		return e.code
	} else if err != nil {
		return Internal
	}
	return Done
}

// Exit is one line of the exit codes in a command's help. Text says when the command ends with Code.
type Exit struct {
	Code Code
	Text string
}

const exits = "exits" // the annotation that holds the exit codes of a command

// always are the lines that every command's help has. A command may replace the text of a line.
var always = []Exit{{Done, "done"}, {Usage, "usage error: a bad flag or argument"}, {Internal, "internal error"}}

// Exits adds a list of exit codes to the help of c, and returns c. The codes Done, Usage and Internal are listed even if own
// lacks them.
func Exits(c *cobra.Command, own ...Exit) *cobra.Command {
	for _, e := range always {
		if !slices.ContainsFunc(own, func(o Exit) bool { return o.Code == e.Code }) {
			own = append(own, e)
		}
	}
	slices.SortFunc(own, func(a, b Exit) int { return int(a.Code - b.Code) })
	var lines []string
	if c.Long == "" {
		c.Long = c.Short + "."
	}
	c.Long += "\n\nExit codes:"
	for _, e := range own {
		c.Long += fmt.Sprintf("\n  %-3d %s", e.Code, e.Text)
		lines = append(lines, fmt.Sprintf("| %d | %s |", e.Code, e.Text))
	}
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[exits] = strings.Join(lines, "\n")
	return c
}

// New returns the root command of a program. It adds the commands version, help and completion. A command that has subcommands
// prints its help when it is called without one.
func New(name, short, long string, commands ...*cobra.Command) *cobra.Command {
	root := &cobra.Command{Use: name, Short: short, Long: long, SilenceErrors: true, SilenceUsage: true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true}}
	// Cobra's own --version hides a mistake in the rest of the command line.
	version := root.Flags().Bool("version", false, "print the version of this build")
	root.RunE = func(c *cobra.Command, args []string) error {
		if *version && len(args) == 0 {
			return printVersion(c, args)
		}
		if len(args) > 0 || c.ArgsLenAtDash() >= 0 || c.Flags().Changed("version") {
			return Usagef("see %s --help", name)
		}
		return c.Help()
	}
	root.SetHelpCommand(helpCommand(root))
	root.AddCommand(commands...)
	root.AddCommand(completionCommand(), &cobra.Command{Use: "version", Short: "Print the version of this build",
		Args: cobra.NoArgs, RunE: printVersion})
	for _, c := range All(root)[1:] {
		if c.HasSubCommands() {
			c.Args, c.RunE = cobra.NoArgs, func(c *cobra.Command, _ []string) error { return c.Help() }
		}
		if c.Annotations[exits] == "" {
			Exits(c)
		}
	}
	return root
}

// NoneEmpty refuses an option that is given but empty, as --client-ca "$CA" is if CA is not set. The program would take it as not
// given, and leave out in silence what the user asked for. Make it the PersistentPreRunE of the root command.
func NoneEmpty(c *cobra.Command, _ []string) (err error) {
	c.Flags().Visit(func(f *pflag.Flag) {
		if f.Value.String() == "" && err == nil {
			err = Usagef("--%s is given and empty", f.Name)
		}
	})
	return err
}

// All returns c and every command below it, except the help command.
func All(c *cobra.Command) []*cobra.Command {
	all := []*cobra.Command{c}
	for _, below := range c.Commands() {
		if below.Name() != "help" {
			all = append(all, All(below)...)
		}
	}
	return all
}

// ends returns the signals that end a program. Under nohup a program ignores SIGHUP. Asking for the signal would undo that.
func ends() []os.Signal {
	all := []os.Signal{syscall.SIGINT, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		all = append(all, syscall.SIGHUP)
	}
	return all
}

// patience is how long a second signal is ignored. timeout(1) sends a signal twice at once, and that must not stop the clean-up.
var patience = time.Second

// Main runs the command line of this process, and returns the exit code for os.Exit. SIGINT, SIGTERM and SIGHUP end the context
// of the command. A second signal, a second or more after the first, kills the process.
//
// stamp is the version that the linker wrote into a variable of the main package. Version returns it from then on. Pass "" if
// the build has no stamp: the version then comes from Go's build information. The variable has to be in the main package,
// because the linker says nothing when the package that -X names has no such variable.
func Main(root *cobra.Command, stamp string) int {
	stamped = stamp
	ctx, stop := signal.NotifyContext(context.Background(), ends()...)
	defer stop()
	// Without this, a clean-up that hangs could not be stopped by a second signal.
	context.AfterFunc(ctx, func() { time.AfterFunc(patience, stop) }) //nolint:forbidigo // no logic waits for it
	return int(Run(ctx, root, os.Args[1:], os.Stdout, os.Stderr))
}

// OutliveReaders keeps the process alive when the reader of its stdout or stderr is gone. A write there then returns an error
// instead of killing the process. Call it in a command that serves. It does not change the programs that this process starts.
func OutliveReaders() { signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE) }

// Run runs the command line args, prints an error to stderr, and returns the exit code. Tests call it in place of Main.
func Run(ctx context.Context, root *cobra.Command, args []string, stdout, stderr io.Writer) Code {
	began := false
	for _, c := range All(root) {
		does := c.RunE
		if does == nil { // Cobra calls Run, which gives no error, or prints the help of a command that does nothing
			continue
		}
		c.RunE = func(c *cobra.Command, args []string) error { began = true; return does(c, args) }
	}
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	c, err := root.ExecuteContextC(ctx)
	switch {
	case err == nil:
		return Done
	case !began: // Cobra refused the command line
		err = Usage.Of(fmt.Errorf("%w\nsee %s --help", err, c.CommandPath()))
	case CodeOf(err) == Internal:
		err = fmt.Errorf("internal error: %w", err)
	}
	fmt.Fprintf(stderr, "%s: %v\n", c.CommandPath(), err)
	return CodeOf(err)
}

// helpCommand replaces Cobra's help command, which exits with 0 for a command that does not exist.
func helpCommand(root *cobra.Command) *cobra.Command {
	return &cobra.Command{Use: "help [command]", Short: "Help about any command",
		ValidArgsFunction: func(_ *cobra.Command, args []string, begins string) (names []string, _ cobra.ShellCompDirective) {
			if c, rest, err := root.Find(args); err == nil && len(rest) == 0 {
				for _, below := range c.Commands() {
					if strings.HasPrefix(below.Name(), begins) {
						names = append(names, below.Name()+"\t"+below.Short)
					}
				}
			}
			return names, cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(_ *cobra.Command, args []string) error {
			c, rest, err := root.Find(args)
			if err != nil || len(rest) > 0 {
				return Usagef("there is no command %q", strings.Join(args, " "))
			}
			c.InitDefaultHelpFlag()
			return c.Help()
		}}
}

func completionCommand() *cobra.Command {
	all := &cobra.Command{Use: "completion", Short: "Generate the autocompletion script for bash, zsh or fish"}
	for shell, write := range map[string]func(*cobra.Command, io.Writer) error{
		"bash": func(root *cobra.Command, w io.Writer) error { return root.GenBashCompletionV2(w, true) },
		"zsh":  (*cobra.Command).GenZshCompletion,
		"fish": func(root *cobra.Command, w io.Writer) error { return root.GenFishCompletion(w, true) },
	} {
		all.AddCommand(&cobra.Command{Use: shell, Short: "Generate the autocompletion script for " + shell, Args: cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error { return write(c.Root(), c.OutOrStdout()) }})
	}
	return all
}
