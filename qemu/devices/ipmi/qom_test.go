// SPDX-License-Identifier: BSD-3-Clause

package ipmi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/qemu/qmp"
)

// emulator is a QEMU's monitor and its client. Its channel 3 has registers, and it acts on some others.
type emulator struct {
	client *qmp.Client
	far    net.Conn
	events chan qmp.Event
	asked  chan string // each register that was set
}

func newQEMU(t *testing.T) *emulator {
	t.Helper()
	near, far := net.Pipe()
	q := &emulator{far: far, events: make(chan qmp.Event, 8), asked: make(chan string, 8)}
	go q.serve()
	client, err := qmp.New(t.Context(), near, qmp.Options{Handler: func(e qmp.Event) { q.events <- e }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close(); far.Close() })
	q.client = client
	return q
}

// restart returns once the client has heard of the restart.
func (q *emulator) restart() {
	fmt.Fprintln(q.far, `{"event": "RESET"}`)
	<-q.events
}

func (q *emulator) serve() {
	fmt.Fprintln(q.far, `{"QMP": {"version": {"qemu": {"micro": 0, "minor": 2, "major": 11}}}}`)
	lines := bufio.NewScanner(q.far)
	for lines.Scan() {
		var c struct {
			Execute   string
			ID        int
			Arguments struct {
				Path, Property string
				Value          *uint32
			}
		}
		if json.Unmarshal(lines.Bytes(), &c) != nil {
			return
		}
		said := `"return": {}`
		switch a := c.Arguments; {
		case a.Property == "odr3":
			said = `"return": 32`
		case a.Property == "str4":
			said = `"error": {"class": "GenericError", "desc": "no such property"}`
		case a.Property == "str2":
			said = `"return": "text"`
		case a.Property == "str5":
			continue // it hangs
		case a.Property == "str1":
			fmt.Fprintln(q.far, `{"event": "RESET"}`)
			said = `"return": 0`
		case a.Value != nil:
			q.asked <- fmt.Sprintf("%s %s %s %d", c.Execute, a.Path, a.Property, *a.Value)
		}
		fmt.Fprintf(q.far, "{%s, \"id\": %d}\n", said, c.ID)
	}
}

func TestRegisters(t *testing.T) {
	q := newQEMU(t)
	three := &qom{q.client, "3", 0}
	if v, err := three.get(t.Context(), odr); v != 32 || err != nil {
		t.Errorf("get = %d, %v", v, err)
	}
	if err := three.set(t.Context(), idr, 0x61); err != nil {
		t.Errorf("set = %v", err)
	}
	if got := <-q.asked; got != "qom-set /machine/soc/lpc idr3 97" {
		t.Errorf("set asks %q", got)
	}
}

func TestKCSOfAnEmulator(t *testing.T) {
	message := Message{Bytes: []byte{6 << 2, 1}}
	t.Run("a channel that is not there", func(t *testing.T) {
		q := newQEMU(t)
		for _, n := range []int{2, 4} {
			if _, err := (&KCS{Monitor: q.client, Channel: n}).Exchange(t.Context(), message); !errors.Is(err, ErrNoChannel) {
				t.Errorf("channel %d gives %v", n, err)
			}
		}
	})
	t.Run("a restart in the middle of a message ends it, and one before it does not", func(t *testing.T) {
		q := newQEMU(t)
		k := &KCS{Monitor: q.client, Channel: 1}
		for range 2 {
			if _, err := k.Exchange(t.Context(), message); !errors.Is(err, ErrRestarted) {
				t.Errorf("a restart before the answer gives %v", err)
			}
		}
		k.Channel = 2
		if _, err := k.Exchange(t.Context(), message); !errors.Is(err, ErrNoChannel) {
			t.Errorf("a message after the restart gives %v", err)
		}
	})
	t.Run("a monitor that hangs holds up nobody whose context ends", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			q := newQEMU(t)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			from := time.Now()
			_, err := (&KCS{Monitor: q.client, Channel: 5}).Exchange(ctx, message)
			if !errors.Is(err, ErrUntaken) || !errors.Is(err, context.DeadlineExceeded) || time.Since(from) != time.Second {
				t.Errorf("Exchange = %v after %v", err, time.Since(from))
			}
		})
	})
	t.Run("a monitor that is gone", func(t *testing.T) {
		q := newQEMU(t)
		q.client.Close()
		if _, err := (&KCS{Monitor: q.client, Channel: 3}).Exchange(t.Context(), message); !errors.Is(err, qmp.ErrBroken) {
			t.Errorf("Exchange = %v", err)
		}
	})
}
