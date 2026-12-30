// SPDX-License-Identifier: BSD-3-Clause

package ipmi

import "errors"

// SSIF carries a message in blocks of up to 32 bytes, each a write or a read of an SMBus command.
//
// A request of up to 32 bytes is one block. A longer one is a first block of 32 bytes, middle blocks of 32, and a last of 1 to
// 32. An answer of up to 32 bytes is one block too. A longer one starts with a block that has the marker 0x00 0x01 and 30 bytes
// of the message. Each later block has its number, from 0, and 31 bytes. The last has the number 0xFF and 0 to 31 bytes.

// The SMBus commands of the blocks.
const (
	writeOnly  byte = 2 // a request of one block
	writeFirst byte = 6 // the first of several
	writeMid   byte = 7
	writeLast  byte = 8
	readFirst  byte = 3 // an answer's first or only block
	readMore   byte = 9 // a later block of an answer
)

const (
	maxBlock  = 32
	maxSSIF   = 255 // bytes of a message or an answer
	lastBlock = 0xff
)

var (
	// errEmpty is a first block without bytes: the controller has no answer to give.
	errEmpty = errors.New("ipmi: the answer is empty")
	// errBlock is a block of the wrong size or number, or one after the last.
	errBlock = errors.New("ipmi: a block of the answer is out of place")
	// errLong is an answer of more than maxSSIF bytes.
	errLong = errors.New("ipmi: the answer is over the bound")
)

// part is one block of a request: the SMBus command that writes it, and its data.
type part struct {
	cmd  byte
	data []byte
}

// cut splits a message into the blocks that send it.
func cut(msg []byte) ([]part, error) {
	if len(msg) < 2 || len(msg) > maxSSIF {
		return nil, ErrLength
	}
	if len(msg) <= maxBlock {
		return []part{{writeOnly, msg}}, nil
	}
	var out []part
	for len(msg) > 0 {
		n := min(len(msg), maxBlock)
		cmd := writeMid
		switch {
		case len(out) == 0:
			cmd = writeFirst
		case len(msg) == n:
			cmd = writeLast
		}
		out = append(out, part{cmd, msg[:n]})
		msg = msg[n:]
	}
	return out, nil
}

// incoming is an answer whose blocks are still being read. msg is the answer once it is whole.
type incoming struct {
	msg   []byte
	more  bool // later blocks follow
	next  byte // the number of the next block
	ended bool
}

// start takes the first block of an answer, and returns true if that is all of it.
func (a *incoming) start(block []byte) (bool, error) {
	*a = incoming{}
	switch {
	case len(block) == 0:
		return false, errEmpty
	case len(block) > maxBlock:
		return false, errBlock
	case len(block) == maxBlock && block[0] == 0 && block[1] == 1:
		a.msg, a.more = append(a.msg, block[2:]...), true
		return false, nil
	case len(block) < 3: // a netfn, a command and a completion code
		return false, errBlock
	}
	a.msg, a.ended = append(a.msg, block...), true
	return true, nil
}

// add takes a later block of the answer, and returns true if that was the last.
func (a *incoming) add(block []byte) (bool, error) {
	switch {
	case !a.more || a.ended || len(block) == 0 || len(block) > maxBlock:
		return false, errBlock
	case block[0] == lastBlock:
	case block[0] != a.next || len(block) != maxBlock:
		return false, errBlock
	}
	if len(a.msg)+len(block)-1 > maxSSIF {
		return false, errLong
	}
	a.msg = append(a.msg, block[1:]...)
	if block[0] == lastBlock {
		a.ended = true
		return true, nil
	}
	a.next++
	return false, nil
}
