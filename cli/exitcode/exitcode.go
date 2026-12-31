// SPDX-License-Identifier: BSD-3-Clause

// Package exitcode has the exit codes that commands share, and gives an error the code that its command ends with. Package
// program ends a process with the code of the error that a command returns.
package exitcode

import (
	"errors"
	"fmt"
)

// Code is an exit code. The codes below mean the same in every command. A program's own codes start at 10.
type Code int

// The codes of every command.
const (
	Done        Code = 0
	Findings    Code = 1   // the command finished, and found a problem in what it examined
	Usage       Code = 2   // the command line is wrong, or a file or an address that it names
	Unreachable Code = 3   // a server or a device did not answer
	Refused     Code = 4   // the command would break a safety rule
	Internal    Code = 5   // the program itself failed. An error without a code counts as this
	Interrupted Code = 130 // a signal ended the command, as a shell has it for Ctrl-C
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

// Of returns the code of err: Done for nil, and Internal for an error without a code.
func Of(err error) Code {
	if e, has := errors.AsType[*ended](err); has {
		return e.code
	} else if err != nil {
		return Internal
	}
	return Done
}
