// SPDX-License-Identifier: BSD-3-Clause

package pldm

import (
	"bytes"
	"errors"
	"slices"
	"time"

	"github.com/sineferro/libhootl/qemu/devices/pldm/internal/mctp"
	"github.com/sineferro/libhootl/qemu/devices/pldm/internal/message"
)

const (
	// remembered is how long an instance ID stands for its request, and kept how many answers are held for it. Only the
	// answers of requests that change something are held, and none past a change of state, so that a request comes again
	// as a retry and never as a new one.
	remembered = 6 * time.Second
	kept       = 8
)

// answered is a request that succeeded and its answer, given again where the request comes again.
type answered struct {
	eid           uint8
	request, body []byte
	at            time.Time
}

// message takes a PLDM message: a request to answer, or an answer to the device's own request.
func (d *Device) message(m mctp.Message, now time.Time) {
	h, data, err := message.Decode(m.Body)
	if err != nil {
		d.drop(err)
		return
	}
	switch {
	case !h.Request:
		d.answer(m, h, data, now)
		return
	case h.Datagram || !m.TagOwner:
		d.drop(message.ErrHeader)
		return
	}
	d.done = slices.DeleteFunc(d.done, func(a answered) bool { return now.Sub(a.at) >= remembered })
	for _, a := range d.done {
		if a.eid == m.SrcEID && bytes.Equal(a.request, m.Body) {
			d.respond(m, a.body)
			d.heard(now)
			return
		}
	}
	code, out := message.UnsupportedCommand, []byte(nil)
	var then func()
	switch h.Type {
	case message.TypeBase:
		code, out = d.base(h.Command, data)
	case message.TypeUpdate:
		code, out, then = d.firmware(h.Command, data, now)
		if h.Command == message.CmdRequestUpdate && code == message.Success {
			d.agent = m.SrcEID
		}
		d.heard(now)
	default:
		code = message.InvalidType
	}
	body := h.AppendResponse(nil, code, out)
	d.respond(m, body)
	if code == message.Success && !readOnly(h.Type, h.Command) {
		if len(d.done) == kept {
			d.done = slices.Delete(d.done, 0, 1)
		}
		d.done = append(d.done, answered{m.SrcEID, bytes.Clone(m.Body), body, now})
	}
	// The answer goes before what the command has the device ask.
	if then != nil {
		then()
	}
}

func readOnly(typ, cmd uint8) bool {
	if typ == message.TypeBase {
		return cmd != message.CmdSetTID
	}
	return cmd == message.CmdQueryDeviceIdentifiers || cmd == message.CmdGetFirmwareParameters || cmd == message.CmdGetStatus
}

func (d *Device) base(cmd uint8, data []byte) (uint8, []byte) {
	switch cmd {
	case message.CmdSetTID:
		tid, err := message.DecodeSetTID(data)
		if err != nil {
			return codeOf(err), nil
		}
		d.tid = tid
		return message.Success, nil
	case message.CmdGetTID:
		return message.Success, []byte{d.tid}
	case message.CmdGetTypes:
		return message.Success, message.TypesData(message.TypeBase, message.TypeUpdate)
	case message.CmdGetVersion:
		r, err := message.DecodeGetVersion(data)
		version, known := versionOf(r.Type)
		switch {
		case err != nil:
			return codeOf(err), nil
		case !known:
			return message.InvalidTypeQuery, nil
		case r.Operation != 1: // the one part is the first
			return message.InvalidOperation, nil
		}
		return message.Success, message.VersionData(version)
	case message.CmdGetCommands:
		typ, asked, err := message.DecodeGetCommands(data)
		version, known := versionOf(typ)
		switch {
		case err != nil:
			return codeOf(err), nil
		case !known:
			return message.InvalidTypeQuery, nil
		case asked != version:
			return message.InvalidVersionQuery, nil
		}
		if typ == message.TypeBase {
			return message.Success, message.CommandsData(message.CmdSetTID, message.CmdGetTID, message.CmdGetVersion,
				message.CmdGetTypes, message.CmdGetCommands)
		}
		return message.Success, message.CommandsData(message.CmdQueryDeviceIdentifiers, message.CmdGetFirmwareParameters,
			message.CmdRequestUpdate, message.CmdPassComponentTable, message.CmdUpdateComponent, message.CmdActivateFirmware,
			message.CmdGetStatus, message.CmdCancelUpdateComponent, message.CmdCancelUpdate)
	}
	return message.UnsupportedCommand, nil
}

func versionOf(typ uint8) (uint32, bool) {
	switch typ {
	case message.TypeBase:
		return message.VersionBase, true
	case message.TypeUpdate:
		return message.VersionUpdate, true
	}
	return 0, false
}

func codeOf(err error) uint8 {
	if errors.Is(err, message.ErrLength) {
		return message.InvalidLength
	}
	return message.InvalidData
}
