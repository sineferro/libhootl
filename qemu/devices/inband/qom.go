// SPDX-License-Identifier: BSD-3-Clause

package inband

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/sineferro/libhootl/qemu/qmp"
)

// lpc is the path of the device that has the registers, in QEMU's machines with an Aspeed controller.
const lpc = "/machine/soc/lpc"

// qom reaches a channel's registers as properties of QEMU's objects, for one message.
type qom struct {
	monitor *qmp.Client
	channel string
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
	args := map[string]any{"path": lpc, "property": [...]string{idr: "idr", odr: "odr", str: "str"}[r] + q.channel}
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
