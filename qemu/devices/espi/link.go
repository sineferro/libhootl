// SPDX-License-Identifier: BSD-3-Clause

package espi

import "encoding/binary"

// channel is a channel of the bus whose messages have numbers.
type channel int

const (
	oobChannel channel = iota
	flashChannel
	channels = 2
)

// code is the channel's number on the bus.
func (c channel) code() byte { return byte(c) + 2 } //nolint:gosec // one of two

func (c channel) kind() byte {
	if c == oobChannel {
		return typeOOB
	}
	return typeFlash
}

// link keeps the numbers of the messages over all connections. If a connection ends before a message is acknowledged, the numbers
// tell whether the message arrived, so that it is neither lost nor handled twice.
type link struct {
	id   uint64
	peer uint64
	// taken has the number of the last message received on each channel, and sent that of the last one sent.
	taken, sent [channels]uint32
	// waiting has the message on each channel that the other end has not acknowledged yet, or nil.
	waiting [channels][]byte
}

func (l *link) hello() hello { return hello{version: version, id: l.id, knows: l.peer, taken: l.taken} }

// renew gives this end a new identity, which the other end does not know.
func (l *link) renew(id uint64) { *l = link{id: id} }

// meet handles the other end's hello. If both ends know each other, the numbers continue. If not, both start from 0 and fresh is
// true. Numbers that do not fit together are an error.
func (l *link) meet(h hello) (fresh bool, err error) {
	if h.id != l.peer || h.knows != l.id {
		*l = link{id: l.id, peer: h.id}
		return true, nil
	}
	for c := range channel(channels) {
		switch {
		case h.taken[c] == l.sent[c]:
			l.waiting[c] = nil
		case l.waiting[c] == nil || h.taken[c] != l.sent[c]-1:
			return false, errWrong
		}
	}
	return false, nil
}

// untaken returns the messages that the other end has not received, to be sent again. With drop it forgets them instead, and
// their numbers are used again.
func (l *link) untaken(drop bool) (again []frame) {
	for c := range channel(channels) {
		switch {
		case l.waiting[c] == nil:
		case drop:
			l.sent[c], l.waiting[c] = l.sent[c]-1, nil
		default:
			again = append(again, frame{c.kind(), l.waiting[c]})
		}
	}
	return again
}

// free reports whether a message can be sent on c, because the last one was acknowledged.
func (l *link) free(c channel) bool { return l.waiting[c] == nil }

// send returns a message for c with the next number. The first 4 bytes of body are for the number.
func (l *link) send(c channel, body []byte) frame {
	l.sent[c]++
	binary.LittleEndian.PutUint32(body, l.sent[c])
	l.waiting[c] = body
	return frame{c.kind(), body}
}

// take receives a message on c, which must have the next number, and returns the acknowledgement.
func (l *link) take(c channel, body []byte) (frame, error) {
	number := binary.LittleEndian.Uint32(body)
	if number != l.taken[c]+1 {
		return frame{}, errWrong
	}
	l.taken[c] = number
	return taken(c, number), nil
}

// gone handles the other end's acknowledgement of a message.
func (l *link) gone(b []byte) error {
	c := channel(int(b[0]) - 2)
	if c < 0 || c >= channels || b[1] > 1 || l.waiting[c] == nil || binary.LittleEndian.Uint32(b[2:]) != l.sent[c] {
		return errWrong
	}
	l.waiting[c] = nil
	return nil
}
