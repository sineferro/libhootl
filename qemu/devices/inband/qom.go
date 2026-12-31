// SPDX-License-Identifier: BSD-3-Clause

package inband

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/qemu/qmp"
)

// lpc is the path of the device that has the registers, in QEMU's machines with an Aspeed controller.
const lpc = "/machine/soc/lpc"

type register int

// The registers of a KCS channel, and those of BT.
const (
	idr register = iota // what the server writes
	odr                 // what the controller writes
	str                 // the status
	btCtrl
	btData
)

// names are those of the registers in QEMU, where a number follows for a channel of KCS.
var names = [...]string{idr: "idr", odr: "odr", str: "str", btCtrl: "bt-ctrl", btData: "bt-data"}

// registers are those of one interface. Any error ends the message.
type registers interface {
	get(ctx context.Context, r register) (uint32, error)
	set(ctx context.Context, r register, v uint32) error
}

const pollEvery = 10 * time.Millisecond

// poll reads a register until ok returns true for it. It fails with ErrStalled once step has ended, and with the error of a read.
func poll(ctx, step context.Context, clk clock.Clock, regs registers, r register, ok func(uint32) bool) (uint32, error) {
	for {
		if step.Err() != nil {
			return 0, ErrStalled
		}
		v, err := regs.get(ctx, r)
		if err != nil || ok(v) {
			return v, err
		}
		_ = clock.Wait(step, clk, pollEvery)
	}
}

// qom reaches the registers as properties of QEMU's objects, for one message.
type qom struct {
	monitor *qmp.Client
	channel string // the number of a channel of KCS, and nothing for BT
	resets  uint64 // when the message began
}

func (q *qom) get(ctx context.Context, r register) (uint32, error) {
	raw, err := q.ask(ctx, "qom-get", r, nil)
	if err != nil {
		return 0, err
	}
	var v uint32
	if json.Unmarshal(raw, &v) != nil {
		return 0, ErrNoChannel
	}
	return v, nil
}

func (q *qom) set(ctx context.Context, r register, v uint32) error {
	_, err := q.ask(ctx, "qom-set", r, &v)
	return err
}

func (q *qom) ask(ctx context.Context, command string, r register, v *uint32) (json.RawMessage, error) {
	args := map[string]any{"path": lpc, "property": names[r] + q.channel}
	if v != nil {
		args["value"] = *v
	}
	raw, resets, err := q.monitor.QueryCounting(ctx, command, args, reset)
	switch {
	case errors.Is(err, qmp.ErrRefused):
		return nil, ErrNoChannel
	case err != nil:
		return nil, err
	case resets > q.resets:
		return nil, ErrRestarted
	}
	return raw, nil
}
