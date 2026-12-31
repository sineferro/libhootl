// SPDX-License-Identifier: BSD-3-Clause

package e2e_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/sineferro/libhootl/ipmi"
	"github.com/sineferro/libhootl/qemu/devices/inband"
	"github.com/sineferro/libhootl/qemu/qmp"
)

// The ports of a server's KCS interface.
const (
	kcsData   = 0xca2
	kcsStatus = kcsData + 1
)

// kcs waits until the interface has taken the last byte, and has one to give if it is in the read state. It gives the state.
func (m *machine) kcs() uint32 {
	const full, taking = 1, 2
	for end := time.Now().Add(failsafe); time.Now().Before(end); {
		s := m.number(m.qtest("inb %#x", kcsStatus))
		if s&taking == 0 && (s&errorState != readState || s&full != 0) {
			return s & errorState
		}
	}
	m.t.Fatal("the interface does not go on")
	return errorState
}

// askKCS sends a request as the server's software does, and gives the bytes of the answer.
func (m *machine) askKCS(request []byte) (answer []byte) {
	put := func(port int, b byte) uint32 {
		m.qtest("outb %#x %#x", port, b)
		return m.kcs()
	}
	last := len(request) - 1
	put(kcsStatus, 0x61)
	for _, b := range request[:last] {
		put(kcsData, b)
	}
	put(kcsStatus, 0x62)
	for state := put(kcsData, request[last]); state == readState; state = put(kcsData, 0x68) {
		answer = append(answer, byte(m.number(m.qtest("inb %#x", kcsData))))
	}
	return answer
}

// The registers of the server's SMBus controller, whose transfers of a block end at once.
const (
	smbus        = 0xb100
	smbusControl = smbus + 2
	smbusCommand = smbus + 3
	smbusAddress = smbus + 4
	smbusLength  = smbus + 5
	smbusBlock   = smbus + 7
	smbusMode    = smbus + 0xd
	bmcAddress   = 0x10
)

// smbusTransfer runs a transfer, and says whether it was taken.
func (m *machine) smbusTransfer(command byte, read int) bool {
	m.qtest("outb %#x %#x", smbus, 0xff) // the status of the last
	m.qtest("outb %#x %#x", smbusAddress, bmcAddress<<1|read)
	m.qtest("outb %#x %#x", smbusCommand, command)
	m.qtest("outb %#x %#x", smbusControl, 1<<6|5<<2) // starts a block
	m.qtest("inb %#x", smbus)                        // which QEMU runs only now
	return m.number(m.qtest("inb %#x", smbus))&4 == 0
}

// smbusRead is the block that a command gives, empty for a command that is refused.
func (m *machine) smbusRead(command byte) []byte {
	if !m.smbusTransfer(command, 1) {
		return nil
	}
	block := make([]byte, m.number(m.qtest("inb %#x", smbusLength)))
	for i := range block {
		block[i] = byte(m.number(m.qtest("inb %#x", smbusBlock)))
	}
	return block
}

// askSMBus is askKCS over the SMBus, for a request of one block.
func (m *machine) askSMBus(request []byte) (answer []byte) {
	m.qtest("outb %#x 2", smbusMode) // whole blocks
	m.qtest("outb %#x %#x", smbusLength, len(request))
	for _, b := range request {
		m.qtest("outb %#x %#x", smbusBlock, b)
	}
	if !m.smbusTransfer(ssifWrite, 0) {
		m.t.Fatal("the controller refuses the request")
	}
	// Until the controller has answered, a read gives what it said to the request before, or is refused.
	for end := time.Now().Add(failsafe); time.Now().Before(end); {
		block := m.smbusRead(ssifRead)
		rest, more := bytes.CutPrefix(block, []byte{0, 1})
		if len(rest) < 2 || rest[1] != request[1] {
			continue
		}
		answer = rest
		for more {
			if block = m.smbusRead(9); len(block) == 0 {
				m.t.Fatal("the controller refuses a later block")
			}
			answer, more = append(answer, block[1:]...), block[0] != 0xff
		}
		return answer
	}
	m.t.Fatal("no answer")
	return nil
}

// What of the controller's answer reaches the server: all of one up to the most that its interface takes, and what fits of a
// longer one with a completion code that says so. Past what QEMU takes at all, the code comes alone. The next answer is fine.
func TestServe(t *testing.T) {
	for _, c := range []struct {
		name    string
		machine []string
		ask     func(m *machine, request []byte) []byte
		most    int // bytes of data
	}{
		{"KCS", []string{"-machine", "q35", "-device", "isa-ipmi-kcs,bmc=bmc0,ioport=0xca2"}, (*machine).askKCS, 297},
		{"SMBus", []string{"-machine", "pc", "-device", "smbus-ipmi,bmc=bmc0,address=0x10"}, (*machine).askSMBus, 252},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := socket(t)
			m := start(t, x86, qmp.Options{}, append([]string{"-chardev", listening("bmc", path),
				"-device", "ipmi-bmc-extern,id=bmc0,chardev=bmc"}, c.machine...)...)
			conn := m.dial(path)
			served := make(chan error, 1)
			data := bytes.Repeat([]byte{0xa0, 0xa1, 0xaa, 0x55}, 100) // the marks of frames among them
			go func() {
				served <- inband.Serve(conn, func(r ipmi.Request) ipmi.Answer {
					return ipmi.Answer{Data: data[:int(r.Data[0])|int(r.Data[1])<<8]}
				})
			}()
			for i, n := range []int{0, 1, 40, c.most, c.most + 1, 297, 298, 400, 1} {
				command := byte(i)
				want := append([]byte{0x1c, command, 0}, data[:n]...)
				switch {
				case n > 297:
					want = []byte{0x1c, command, 0xc6}
				case n > c.most:
					want = append([]byte{0x1c, command, 0xc6}, data[:c.most]...)
				}
				if got := c.ask(m, []byte{0x18, command, byte(n), byte(n >> 8)}); !bytes.Equal(got, want) {
					t.Errorf("%d bytes of data reach the server as %d bytes, % x", n, len(got), got[:min(len(got), 8)])
				}
			}
			conn.Close()
			<-served
		})
	}
}
