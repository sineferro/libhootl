// SPDX-License-Identifier: BSD-3-Clause

// Command lamp is an example of a program that is built on this library: it simulates the lamps of a house. The guide "A program
// and its API" in docs/guides goes through it.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"

	"github.com/danielgtaylor/huma/v2"
	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/api/endpoint"
	"github.com/sineferro/libhootl/api/eventlog"
	"github.com/sineferro/libhootl/api/operator"
	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/clock/duration"
	"github.com/sineferro/libhootl/files/yamlfile"
	"github.com/sineferro/libhootl/process/watch"
)

var stamped string // set by: go build -ldflags "-X main.stamped=v1.2.3"

// With LAMP_TELL set, a second process tells that URL how this one ended.
func main() {
	os.Exit(watch.Run("lamp", stamped, func() (int, error) { return program.Main(root(), stamped), program.Failure() }))
}

func root() *cobra.Command {
	c := program.New("lamp", "Simulate the lamps of a house",
		"Lamp simulates the lamps of a house.\n\n"+watch.Help("lamp"), serve())
	c.PersistentPreRunE = program.NoneEmpty // so that --state "$STATE" is refused if STATE is not set
	return c
}

// file is what the user writes.
type file struct {
	Version  string            `yaml:"apiVersion"`
	Kind     string            `yaml:"kind"`
	Rooms    []string          `yaml:"rooms"`
	OffAfter duration.Duration `yaml:"offAfter"`
}

var errFile = errors.New("not a file of a house")

func serve() *cobra.Command {
	var at endpoint.Config
	var state string
	c := &cobra.Command{
		Use:   "serve FILE",
		Short: "Simulate the house of a file until a signal",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var f file
			head := yamlfile.Head{Version: "lamp/v1", Kind: "House"}
			if err := yamlfile.ReadFile(args[0], 1<<20, head, errFile, &f); err != nil {
				return exitcode.Usage.Of(err)
			}
			log := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil))
			at.Log, at.Profiles = log, watch.Profiles()
			server, err := endpoint.Open(at) // before the slow part of a start
			if err != nil {
				return err
			}
			defer server.Close()
			h, err := open(clock.Real(), f, state, log)
			if err != nil {
				return exitcode.Usage.Of(err)
			}
			handler := api(h).Handler(server.Tokens())
			// The one line that tells whoever started the program that it serves, and where.
			if err := json.NewEncoder(cmd.OutOrStdout()).Encode(server.Ready()); err != nil {
				return err
			}
			return server.Serve(cmd.Context(), handler)
		},
	}
	c.Flags().StringVar(&at.Address, "listen", "127.0.0.1:0", "where the API is, as `IP:PORT` or unix:/path")
	c.Flags().StringVar(&at.TokenFile, "token-file", "", "the `file` of the API's token, made if it is not there")
	c.Flags().StringVar(&state, "state", "", "the `file` that keeps the lamps for the next run")
	return program.Exits(c, program.Exit{Code: exitcode.Refused, Text: "other users can read the file of the token"})
}

func api(h *house) *operator.API {
	bad := operator.Reason{Status: http.StatusBadRequest, Word: operator.BadBody, Text: "The request is wrong."}
	return operator.New(operator.Config{
		Info: huma.Info{Title: "lamp", Version: "v0"}, Token: "What the file of --token-file has.",
		Refuse: func(err error) huma.StatusError { // such as that the state cannot be saved
			h.log.Error("a call failed", "error", err)
			return operator.Refusal{Status: http.StatusInternalServerError, Reason: operator.InternalError}
		},
		Calls: []operator.Call{{
			Method: http.MethodGet, Path: "/v0/lamps", ID: "lamps", Summary: "The lamps",
			Do: operator.Gives(func(context.Context, *struct{}) ([]lamp, error) { return h.lamps(), nil }),
		}, {
			Method: http.MethodPost, Path: "/v0/lamp/switch", ID: "lamp-switch", Summary: "Switch a lamp",
			Example: `{"room": "hall", "on": true}`,
			Refuses: []operator.Reason{bad, {Status: http.StatusNotFound, Word: "no-lamp", Text: "The room has no lamp."}},
			Do: operator.Does(func(_ context.Context, in *struct{ Body lamp }) error {
				err := h.set(in.Body)
				if errors.Is(err, errNoLamp) {
					return operator.Refusal{Status: http.StatusNotFound, Reason: "no-lamp",
						Detail: fmt.Sprintf("%q", in.Body.Room)}
				}
				return err
			}),
		}, {
			Method: http.MethodGet, Path: "/v0/events", ID: "events", Summary: "What was switched",
			Refuses: []operator.Reason{bad},
			Do: operator.Changes(func(ctx context.Context, q eventlog.Query) (eventlog.Changes[event], error) {
				return h.events.Answer(ctx, clock.Real(), q) // a client waits on the real clock, whatever that of the house does
			}),
		}},
	})
}
