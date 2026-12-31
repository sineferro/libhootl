// SPDX-License-Identifier: BSD-3-Clause

package pldm

import (
	"bytes"
	"encoding/binary"
	"time"

	"github.com/sineferro/libhootl/qemu/devices/pldm/internal/mctp"
	"github.com/sineferro/libhootl/qemu/devices/pldm/internal/message"
)

// The states of a firmware device.
const (
	idle uint8 = iota
	learn
	ready
	download
	verify
	apply
	activate
)

const (
	// idleAfter is FD_T1, how long the device waits in update mode for its agent; retryAfter FD_T2, how long it waits
	// where the agent asks it to; answerWithin how long it waits for an answer to a request, which it sends again twice.
	idleAfter    = 120 * time.Second
	retryAfter   = time.Second
	answerWithin = 2 * time.Second
	sends        = 3
	// retries is how often a bad answer to a request for data is asked for again.
	retries = 3

	// maxChunk is the most asked for at once, and minChunk the least an agent answers.
	maxChunk = 1024
	minChunk = 32

	errorCode = 0x01

	// The results of a transfer and of an apply.
	resultOK      = 0x00
	resultFailed  = 0x02
	resultGeneric = 0x0a

	// Why the device is in IDLE: told to activate or cancel, or left alone in a state, which is the state and 2.
	reasonActivate = 1
	reasonCancel   = 2

	// The codes a component is refused with.
	codeVersion      = 3
	codePrerequisite = 5
	codeUnfit        = 6

	// progressUnknown is told where the device has no measure of its work.
	progressUnknown = 101
)

// asking is a request of the device's own that waits for its answer.
type asking struct {
	command, instance, tag uint8
	body                   []byte
	sends                  int
	due                    time.Time
	result                 uint8 // the one the request tells
}

func (d *Device) enter(state uint8) {
	if state == d.state {
		return
	}
	d.previous, d.state, d.auxFail, d.done = d.state, state, 0, nil
}

// leave ends what the component in hand was about, and enters state.
func (d *Device) leave(state uint8) {
	d.asked, d.waiting, d.delayUntil = nil, false, time.Time{}
	d.offset, d.size = 0, 0
	d.enter(state)
	if state == idle {
		d.idleAt = time.Time{}
	}
}

// heard restarts FD_T1: the agent is there.
func (d *Device) heard(now time.Time) {
	if d.state != idle && !d.waiting {
		d.idleAt = now.Add(idleAfter)
	}
}

// firmware answers a command of firmware update, and gives what the device does once the answer is on its way.
func (d *Device) firmware(cmd uint8, data []byte, now time.Time) (uint8, []byte, func()) {
	if readOnly(message.TypeUpdate, cmd) && len(data) != 0 {
		return message.InvalidLength, nil, nil
	}
	switch cmd {
	case message.CmdQueryDeviceIdentifiers:
		return d.identifiers()
	case message.CmdGetFirmwareParameters:
		return d.parameters()
	case message.CmdGetStatus:
		return d.getStatus()
	case message.CmdRequestUpdate:
		return d.requestUpdate(data)
	case message.CmdPassComponentTable, message.CmdUpdateComponent, message.CmdActivateFirmware, message.CmdCancelUpdateComponent,
		message.CmdCancelUpdate:
	default:
		return message.UnsupportedCommand, nil, nil
	}
	if d.state == idle {
		return message.NotInUpdateMode, nil, nil
	}
	switch cmd {
	case message.CmdPassComponentTable:
		return d.passComponent(data)
	case message.CmdUpdateComponent:
		return d.updateComponent(data, now)
	case message.CmdActivateFirmware:
		return d.activation(data)
	case message.CmdCancelUpdateComponent:
		if d.state < download {
			return message.InvalidState, nil, nil
		}
		d.leave(ready)
		return message.Success, nil, nil
	}
	d.leave(idle)
	d.reason = reasonCancel
	return message.Success, message.CancelUpdateData(false, 0), nil
}

func (d *Device) identifiers() (uint8, []byte, func()) {
	out, err := message.IdentifiersData([]message.Descriptor{
		{Type: message.DescriptorIANA, Value: binary.LittleEndian.AppendUint32(nil, d.cfg.IANA)},
		{Type: message.DescriptorUUID, Value: d.cfg.UUID[:]},
	})
	if err != nil {
		return errorCode, nil, nil
	}
	return message.Success, out, nil
}

// parameters tells the versions the part holds, the pending one only once the agent has activated it.
func (d *Device) parameters() (uint8, []byte, func()) {
	s := d.look()
	pending := message.String{}
	if d.activated && s.Pending != "" {
		pending = message.ASCII(s.Pending)
	}
	out, err := message.Parameters{ActiveSet: message.ASCII(s.Active), PendingSet: pending, Component: message.Component{
		Classification: message.ClassFirmware, Identifier: d.cfg.Component, Active: message.ASCII(s.Active), Pending: pending,
		ActivationMethods: s.Methods}}.Data()
	if err != nil {
		return errorCode, nil, nil
	}
	return message.Success, out, nil
}

func (d *Device) getStatus() (uint8, []byte, func()) {
	s := message.Status{Current: d.state, Previous: d.previous, Aux: 3, Progress: progressUnknown}
	switch {
	case d.state == idle:
		s.Reason = d.reason
	case d.state >= download && d.auxFail != 0:
		s.Aux, s.AuxStatus = 2, resultGeneric
	case d.state >= download:
		s.Aux = 0
	}
	if d.state == download && d.size > 0 {
		s.Progress = uint8(uint64(d.offset) * 100 / uint64(d.size)) //nolint:gosec // at most 100
	}
	return message.Success, s.Data(), nil
}

func (d *Device) requestUpdate(data []byte) (uint8, []byte, func()) {
	if d.state != idle {
		return message.AlreadyInUpdateMode, nil, nil
	}
	r, err := message.DecodeRequestUpdate(data)
	switch {
	case err != nil:
		return codeOf(err), nil, nil
	case r.Components != 1:
		return message.UnableToInitiate, nil, nil
	}
	d.transfer = min(r.MaxTransfer, maxChunk)
	d.applied, d.activated, d.reason = false, false, 0
	d.leave(learn)
	return message.Success, message.RequestUpdateData(), nil
}

func (d *Device) own(class, id uint16, index uint8) bool {
	return class == message.ClassFirmware && id == d.cfg.Component && index == 0
}

func (d *Device) passComponent(data []byte) (uint8, []byte, func()) {
	if d.state != learn {
		return message.InvalidState, nil, nil
	}
	c, err := message.DecodePassComponent(data)
	if err != nil {
		return codeOf(err), nil, nil
	}
	code := uint8(0)
	if !d.own(c.Classification, c.Identifier, c.Index) {
		code = codeUnfit
	}
	if c.Flag == 4 || c.Flag == 5 { // the last of the table
		d.leave(ready)
	}
	return message.Success, message.PassComponentData(code), nil
}

func (d *Device) updateComponent(data []byte, now time.Time) (uint8, []byte, func()) {
	if d.state != ready {
		return message.InvalidState, nil, nil
	}
	c, err := message.DecodeUpdateComponent(data)
	if err != nil {
		return codeOf(err), nil, nil
	}
	refuse := func(code uint8) (uint8, []byte, func()) {
		return message.Success, message.UpdateComponentData(code), nil
	}
	switch {
	case !d.own(c.Classification, c.Identifier, c.Index) || c.Size == 0 || c.Size > maxImage:
		return refuse(codeUnfit)
	case !c.Version.IsVersion():
		return refuse(codeVersion)
	case d.part == nil || !d.part.Allowed(string(c.Version.Bytes)):
		return refuse(codePrerequisite)
	}
	d.leave(download)
	d.version, d.size, d.bad, d.applied = string(c.Version.Bytes), c.Size, 0, false
	return message.Success, message.UpdateComponentData(0), func() { d.askData(now) }
}

func (d *Device) activation(data []byte) (uint8, []byte, func()) {
	if d.state != ready {
		return message.InvalidState, nil, nil
	}
	self, err := message.DecodeActivate(data)
	switch {
	case err != nil:
		return codeOf(err), nil, nil
	case !d.applied:
		return message.IncompleteUpdate, nil, nil
	case self:
		return message.SelfContainedNotPermitted, nil, nil
	}
	d.activated = true
	d.leave(activate)
	d.leave(idle)
	d.reason = reasonActivate
	return message.Success, message.ActivateData(0), nil
}

// request sends a request of the device's own, which tells result where it ends something.
func (d *Device) request(cmd uint8, data []byte, result uint8, now time.Time) {
	d.instance, d.tag = (d.instance+1)&0x1f, (d.tag+1)&7
	h := message.Header{Instance: d.instance, Request: true, Type: message.TypeUpdate, Command: cmd}
	d.asked = &asking{command: cmd, instance: d.instance, tag: d.tag, body: append(h.Append(nil), data...), result: result}
	d.sendAsked(now)
}

func (d *Device) sendAsked(now time.Time) {
	a := d.asked
	a.sends++
	a.due = now.Add(answerWithin)
	d.post(mctp.Message{DestEID: d.agent, TagOwner: true, Tag: a.tag, Type: mctp.TypePLDM, Body: bytes.Clone(a.body)})
}

// want is how much the device asks for next: what is left, but no less than an agent answers and no more than both take.
func (d *Device) want() uint32 { return min(max(d.size-d.offset, minChunk), d.transfer) }

func (d *Device) askData(now time.Time) {
	d.request(message.CmdRequestFirmwareData, message.FirmwareDataRequest(d.offset, d.want()), 0, now)
}

func (d *Device) transferred(result uint8, now time.Time) {
	d.request(message.CmdTransferComplete, []byte{result}, result, now)
}

// again counts a bad answer, and says whether the same data is to be asked for once more; if not, the transfer is given up.
func (d *Device) again(now time.Time) bool {
	if d.bad++; d.bad > retries {
		d.transferred(resultGeneric, now)
		return false
	}
	return true
}

// answer takes the agent's answer to the device's request.
func (d *Device) answer(m mctp.Message, h message.Header, data []byte, now time.Time) {
	a := d.asked
	if a == nil || m.TagOwner || m.Tag != a.tag || m.SrcEID != d.agent || h.Type != message.TypeUpdate ||
		h.Command != a.command || h.Instance != a.instance {
		d.drop(errUnasked)
		return
	}
	d.asked = nil
	d.heard(now)
	code, data := data[0], data[1:]
	if a.command == message.CmdRequestFirmwareData {
		d.data(code, data, now)
		return
	}
	if code != message.Success {
		return
	}
	if a.result != resultOK {
		d.auxFail = 1
		return
	}
	switch a.command {
	case message.CmdTransferComplete:
		d.enter(verify)
		d.request(message.CmdVerifyComplete, []byte{resultOK}, resultOK, now)
	case message.CmdVerifyComplete:
		d.enter(apply)
		d.write(now)
	case message.CmdApplyComplete:
		d.applied = true
		d.leave(ready)
	}
}

// data takes an answer to a request for data.
func (d *Device) data(code uint8, data []byte, now time.Time) {
	switch {
	case code == message.RetryData:
		if d.again(now) {
			d.delayUntil = now.Add(retryAfter)
		}
	case code == message.CancelPending: // the cancel is coming
	case code != message.Success || len(data) != int(d.want()):
		if d.again(now) {
			d.askData(now)
		}
	default:
		n := min(d.want(), d.size-d.offset)
		d.offset, d.bad = d.offset+n, 0
		if d.offset == d.size {
			d.transferred(resultOK, now)
			return
		}
		d.askData(now)
	}
}

// write hands the version to the part, on the way into APPLY.
func (d *Device) write(now time.Time) {
	wanted := func() bool { return !d.cut.Load() }
	if d.part == nil || !d.part.Flash(d.version, wanted) {
		if !wanted() {
			return
		}
		d.request(message.CmdApplyComplete, message.ApplyCompleteRequest(resultFailed, 0), resultFailed, now)
		return
	}
	// How long the part takes is not the agent's silence.
	d.waiting, d.idleAt = true, time.Time{}
	d.changed(now)
}

// changed looks at the part again, where the device waits for it.
func (d *Device) changed(now time.Time) {
	s := d.look()
	if !d.waiting || s.Gone || s.Applying {
		return
	}
	result := uint8(resultFailed)
	if !s.FellBack && (s.Pending == d.version || s.Active == d.version) {
		result = resultOK
	}
	d.waiting = false
	d.heard(now)
	d.request(message.CmdApplyComplete, message.ApplyCompleteRequest(result, 0), result, now)
}

// expire does what is due at now.
func (d *Device) expire(now time.Time) {
	due := func(t time.Time) bool { return !t.IsZero() && !now.Before(t) }
	if due(d.idleAt) {
		why := d.state + 2
		d.leave(idle)
		d.reason = why
		return
	}
	if due(d.delayUntil) {
		d.delayUntil = time.Time{}
		d.askData(now)
	}
	if a := d.asked; a != nil && due(a.due) {
		switch {
		case a.sends < sends:
			d.sendAsked(now)
		case a.command == message.CmdRequestFirmwareData:
			d.asked = nil
			d.transferred(resultGeneric, now)
		default:
			d.asked = nil
		}
	}
}
