// SPDX-License-Identifier: BSD-3-Clause

package qemutest

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sineferro/libhootl/process/group"
	"github.com/sineferro/libhootl/qemu/child"
)

// The test binary stands in for the program: run by a name that a test linked it under, it plays a monitor on descriptor 3
// and a console on 4, as the settings in the file beside it say, and is held by a connection to the test that started it.

// Player is the devices of a project, played in the fake's process. Its methods may be called from several goroutines, and
// it must not hold a lock that Reset takes while it calls a method of the Fake.
type Player interface {
	// Answer is asked about each command of the monitor before the fake answers it, but for one that Conf has it hang at
	// or refuse. It returns whether it answered the command by Fake.Return or Fake.Refuse, or holds it. It tells the test
	// of the command by Fake.Saw itself where it does.
	Answer(Command) bool
	// Told is given each line of Proc.Tell, and returns whether the line was its own.
	Told(line json.RawMessage) bool
	// Reset is called as the guest resets, with the writes to the monitor held, so that no answer is between the event and
	// it. It must not call a method of the Fake.
	Reset()
}

// Command is a command of the monitor.
type Command struct {
	Execute   string
	ID        int
	Arguments json.RawMessage
}

// Conf says how the fake program behaves. The file is read afresh by each process, so a test may change it between starts.
type Conf struct {
	Recording string // a recording to play in place of answering by itself
	Run       int    // which process of the recording to play, from 1; 0 for all that it holds as one
	Hang      string // the command it stops answering at, or "greeting" for no greeting at all
	Die       string // what it writes to its standard error before it exits at once
	Dies      int    // how many starts die so, of those that died so before them; 0 for every one
	Silent    bool   // it tells of no reset that it was asked for, as the test does by Proc.Event if any is to be told
	Deaf      bool   // it reads nothing of what is typed at its console until Proc.Listen
	Stray     bool   // it leaves a process in a group of its own, which holds its standard error and outlives it
	// StrayHolds is the descriptor, child.MonitorFD or child.ConsoleFD, that the process left holds instead of standard error.
	StrayHolds int
	Keep       bool   // it tells of no device that it was asked to delete, as the test does by Proc.Event if any is to be told
	Refuse     string // the command it answers with an error
	Class      string // the class of that error, GenericError if empty
	NoType     string // the device type that it has not, where it has every other that it is asked for
	MuteType   string // the device type that it does not answer about, and does not end
	Package    string // what it says after the number of its version, 11.2.0
	Events     string // the trace events it lists when asked for them, in place of running, one to a line
	// Player is handed to the Player that Main was given.
	Player json.RawMessage
}

// settings is the file beside the program.
type settings struct {
	Conf
	Ctl string // where the test listens
}

// Main plays the fake program if this process is the test binary linked under its name, and never returns then;
// otherwise it returns. Call it first in a TestMain. play makes the Player of a fake from Conf.Player, and is nil where
// there are no devices to play.
func Main(play func(*Fake, json.RawMessage) Player) {
	group.Reaper()
	if filepath.Base(os.Args[0]) == "fake" {
		fakeMain(play)
	}
	_ = os.Setenv("GORACE", quickExit(os.Getenv("GORACE")))
}

// quickExit is the race detector's options with its sleep at exit taken out. The fake and the reaper are this test binary,
// so under the detector each of their processes would otherwise wait a second to end, and every test that runs one with it.
func quickExit(options string) string {
	return strings.TrimSpace(options + " atexit_sleep_ms=0")
}

// dies says whether this start is to die: every one where n is 0, else while fewer than n have. A start that dies notes its
// arguments in the file beside the program, a line each.
func dies(n int) bool {
	path := os.Args[0] + ".died"
	b, err := os.ReadFile(path) //nolint:gosec // the file beside the program
	if err != nil && !os.IsNotExist(err) {
		os.Exit(9)
	}
	if n > 0 && bytes.Count(b, []byte("\n")) >= n {
		return false
	}
	line, err := json.Marshal(os.Args[1:])
	if err != nil {
		os.Exit(9)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // as above
	if err == nil {
		_, err = f.Write(append(line, '\n'))
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		os.Exit(9)
	}
	return true
}

func writeConf(path string, c settings) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func fakeMain(play func(*Fake, json.RawMessage) Player) {
	var conf settings
	b, err := os.ReadFile(os.Args[0] + ".json") //nolint:gosec // the file beside the program, which a test wrote
	if err == nil {
		err = json.Unmarshal(b, &conf)
	}
	if err != nil {
		os.Exit(9)
	}
	if conf.Die != "" && dies(conf.Dies) {
		fmt.Fprint(os.Stderr, conf.Die)
		os.Exit(1)
	}
	if n := len(os.Args); n > 2 && os.Args[n-2] == "-trace" && os.Args[n-1] == "help" {
		listEvents(conf.Conf)
	}
	if n := len(os.Args); n > 2 && os.Args[n-2] == "-device" && strings.HasSuffix(os.Args[n-1], ",help") {
		kind := strings.TrimSuffix(os.Args[n-1], ",help")
		if kind == conf.MuteType {
			time.Sleep(time.Hour) // a select without a case would end it, as a deadlock
		}
		if kind != conf.NoType {
			fmt.Println(kind + " options:")
		}
		os.Exit(0)
	}
	ctl, err := net.Dial("tcp", conf.Ctl)
	if err != nil {
		os.Exit(9)
	}
	stray := 0
	if conf.Stray {
		for _, fd := range []int{child.MonitorFD, child.ConsoleFD} {
			if fd != conf.StrayHolds {
				syscall.CloseOnExec(fd)
			}
		}
		cmd := exec.Command("sleep", "600")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if conf.StrayHolds == 0 {
			cmd.Stderr = os.Stderr
		}
		if cmd.Start() != nil {
			os.Exit(9)
		}
		stray = cmd.Process.Pid
	}
	// Go 1.27 may miss a goroutine that enters a blocking read just as a garbage collection stops the program, which then
	// stands still for up to a minute. Reads of these go through the runtime's poller instead.
	for _, fd := range []int{child.MonitorFD, child.ConsoleFD} {
		if syscall.SetNonblock(fd, true) != nil {
			os.Exit(9)
		}
	}
	f := &Fake{ctl: ctl, qmp: os.NewFile(child.MonitorFD, "qmp"), con: os.NewFile(child.ConsoleFD, "console"),
		goOn: make(chan struct{}, 64), monitors: map[string]string{}}
	if play != nil {
		f.player = play(f, conf.Player)
	}
	dir, _ := os.Getwd()
	f.say(map[string]any{"hello": os.Getpid(), "pgid": syscall.Getpgrp(), "args": os.Args[1:], "stray": stray, "dir": dir})
	cr := bufio.NewReader(ctl)
	if _, err := cr.ReadString('\n'); err != nil {
		os.Exit(9)
	}
	go f.control(cr)
	if conf.Recording != "" {
		f.play(conf.Recording, conf.Run)
	} else {
		if !conf.Deaf {
			go f.typed()
		}
		f.serve(conf.Conf)
	}
	select {}
}

// listEvents prints the events and ends, as the program does, once it has kept its arguments beside itself for the test.
// One that hangs at "trace" never ends.
func listEvents(conf Conf) {
	args, _ := json.Marshal(os.Args[1:])
	_ = os.WriteFile(os.Args[0]+".help", args, 0o600) //nolint:gosec // the file beside the program
	fmt.Print(conf.Events)
	if conf.Hang == "trace" {
		time.Sleep(time.Hour)
	}
	os.Exit(0)
}

// Fake is the fake program, in its own process, as its Player sees it. Its methods are safe for concurrent use.
type Fake struct {
	ctl    net.Conn
	qmp    *os.File
	con    *os.File
	player Player
	// goOn lets a recording's console go on past a reset.
	goOn chan struct{}
	mu   sync.Mutex // the writes to the monitor, which the control's events share with the answers

	sm       sync.Mutex        // what the control sets of the answers
	monitor  string            // what a command of the human monitor answers
	monitors map[string]string // what a command line of it answers instead, by the line
	hold     chan struct{}     // where not nil, a command of the human monitor is answered once it is closed
	status   string            // the run state query-status answers, where set
}

// GuestReset has the guest reset: the Player's Reset, and the event that tells of it.
func (f *Fake) GuestReset() { f.reset(`{"guest": true, "reason": "guest-reset"}`) }

// reset calls the Player's Reset and writes the event, if any, under one lock, as QEMU does both at once: an answer between
// them would show the reset's effect untold.
func (f *Fake) reset(event string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.player != nil {
		f.player.Reset()
	}
	if event != "" {
		_, _ = io.WriteString(f.qmp, `{"timestamp": {"seconds": 1, "microseconds": 2}, "event": "RESET", "data": `+event+"}\r\n")
	}
}

func (f *Fake) say(m map[string]any) {
	b, _ := json.Marshal(m)
	f.mu.Lock()
	defer f.mu.Unlock()
	_, _ = f.ctl.Write(append(b, '\n'))
}

// Say gives the test a line of the Player's, which Options.Heard gets.
func (f *Fake) Say(line any) { f.say(map[string]any{"player": line}) }

// Saw tells the test that the command was asked, which Proc.Sync returns and Proc.Await waits for.
func (f *Fake) Saw(c Command) { f.say(map[string]any{"saw": c.Execute, "args": c.Arguments}) }

// Return answers the command with value, as JSON.
func (f *Fake) Return(c Command, value any) {
	b, err := json.Marshal(struct {
		Return any `json:"return"`
		ID     int `json:"id"`
	}{value, c.ID})
	if err != nil {
		os.Exit(9)
	}
	f.write(f.qmp, string(b)+"\r\n")
}

// Refuse answers the command with an error of the class GenericError.
func (f *Fake) Refuse(c Command) { f.refuseAs("GenericError", c.ID) }

func (f *Fake) write(w io.Writer, line string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, _ = io.WriteString(w, line)
}

// set changes what the fake answers by.
func (f *Fake) set(change func()) {
	f.sm.Lock()
	defer f.sm.Unlock()
	change()
}

func (f *Fake) done(id int) { f.write(f.qmp, fmt.Sprintf(`{"return": {}, "id": %d}`+"\r\n", id)) }

func (f *Fake) refuseAs(class string, id int) {
	f.write(f.qmp, fmt.Sprintf(`{"error": {"class": %q, "desc": "refused"}, "id": %d}`+"\r\n", class, id))
}

// control does what the test says: put a line on the monitor or text on the console, write to standard error, exit, or
// answer a ping, which proves everything said before it has been done. What is the Player's is left to it.
func (f *Fake) control(r *bufio.Reader) {
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			os.Exit(0)
		}
		if f.player != nil && f.player.Told(line) {
			continue
		}
		var m struct {
			Monitor        *string
			MonitorFor     string
			HoldMonitor    bool
			ReleaseMonitor bool
			Status         string
			Send           json.RawMessage
			Console        string
			Stderr         string
			Die            *int
			Ping           bool
			Listen         bool
			GoOn           bool
		}
		if json.Unmarshal(line, &m) != nil {
			os.Exit(9)
		}
		switch {
		case m.Monitor != nil && m.MonitorFor != "":
			f.set(func() { f.monitors[m.MonitorFor] = *m.Monitor })
		case m.Monitor != nil:
			f.set(func() { f.monitor = *m.Monitor })
		case m.HoldMonitor:
			f.set(func() { f.hold = make(chan struct{}) })
		case m.ReleaseMonitor:
			f.set(func() {
				close(f.hold)
				f.hold = nil
			})
		case m.Status != "":
			f.set(func() { f.status = m.Status })
		case m.Send != nil:
			f.write(f.qmp, string(m.Send)+"\r\n")
		case m.Console != "":
			f.write(f.con, m.Console)
		case m.Stderr != "":
			fmt.Fprint(os.Stderr, m.Stderr)
		case m.Die != nil:
			os.Exit(*m.Die)
		case m.Listen:
			go f.typed()
		case m.GoOn:
			f.goOn <- struct{}{}
		case m.Ping:
			f.say(map[string]any{"pong": true})
		}
	}
}

// typed tells the test what was typed at the console.
func (f *Fake) typed() {
	buf := make([]byte, 4096)
	for {
		n, err := f.con.Read(buf)
		if n > 0 {
			f.say(map[string]any{"typed": string(buf[:n])})
		}
		if err != nil {
			return
		}
	}
}

const greeting = `{"QMP": {"version": {"qemu": {"micro": 3, "minor": 1, "major": 11}, "package": ""}, "capabilities": ["oob"]}}`

// serve answers every command with an empty return, after saying it was asked, until it reaches the command it hangs at.
func (f *Fake) serve(conf Conf) {
	hang, silent := conf.Hang, conf.Silent
	r := bufio.NewReader(f.qmp)
	if hang == "greeting" {
		go func() { _, _ = io.Copy(io.Discard, r) }()
		return
	}
	f.write(f.qmp, greeting+"\r\n")
	go func() {
		stuck := false
		for {
			line, err := r.ReadBytes('\n')
			if err != nil {
				select {}
			}
			var c Command
			if json.Unmarshal(line, &c) != nil {
				os.Exit(9)
			}
			if c.Execute == "human-monitor-command" {
				f.sm.Lock()
				var line struct {
					CommandLine string `json:"command-line"`
				}
				_ = json.Unmarshal(c.Arguments, &line)
				answer, ok := f.monitors[line.CommandLine]
				if !ok {
					answer = f.monitor
				}
				// Taken before the test is told of the command, which may then change it.
				reply, _ := json.Marshal(struct {
					Return any `json:"return"`
					ID     int `json:"id"`
				}{answer, c.ID})
				hold := f.hold
				f.sm.Unlock()
				f.Saw(c)
				if hold != nil {
					<-hold
				}
				f.write(f.qmp, string(reply)+"\r\n")
				continue
			}
			f.sm.Lock()
			status := f.status
			f.sm.Unlock()
			if c.Execute == "query-version" { // asked once, of the proof of a command line; no test waits for it
				f.write(f.qmp, fmt.Sprintf(`{"return": {"qemu": {"micro": 0, "minor": 2, "major": 11}, "package": %q}, "id": %d}`+
					"\r\n", conf.Package, c.ID))
				continue
			}
			if c.Execute == "query-status" && status != "" {
				f.Saw(c)
				f.write(f.qmp, fmt.Sprintf(`{"return": {"running": %t, "status": %q}, "id": %d}`+"\r\n",
					status == "running", status, c.ID))
				continue
			}
			stuck = stuck || c.Execute == hang
			if !stuck && c.Execute != conf.Refuse && f.player != nil && f.player.Answer(c) {
				continue
			}
			f.Saw(c)
			if stuck {
				continue
			}
			switch {
			case c.Execute == "system_reset" && silent:
				f.reset("")
			case c.Execute == "system_reset":
				f.reset(`{"guest": false, "reason": "host-qmp-system-reset"}`)
			}
			if c.Execute == conf.Refuse {
				f.refuseAs(cmp.Or(conf.Class, "GenericError"), c.ID)
				continue
			}
			if c.Execute == "qom-list-types" {
				var asked struct{ Implements string }
				types := `{"name": "asked for"}`
				if json.Unmarshal(c.Arguments, &asked) == nil && asked.Implements == conf.NoType {
					types = ""
				}
				f.write(f.qmp, fmt.Sprintf(`{"return": [%s], "id": %d}`+"\r\n", types, c.ID))
				continue
			}
			f.done(c.ID)
			var device struct{ ID string }
			if c.Execute == "device_del" && !conf.Keep && json.Unmarshal(c.Arguments, &device) == nil {
				f.write(f.qmp, `{"timestamp": {"seconds": 1, "microseconds": 2}, "event": "DEVICE_DELETED", "data": `+
					fmt.Sprintf(`{"device": %q, "path": "/machine/peripheral/%s"}}`, device.ID, device.ID)+"\r\n")
			}
		}
	}()
}

// play plays a recording: on the monitor, what QEMU said up to the next message that it was sent, then that message,
// required to be the next of the recording's; and on the console, the guest's text and what is typed, each required to
// be the next. The two streams are played apart, as they are not recorded in an order that holds between them. Only a
// reset parts the console's text in two: what comes after waits for Proc.GoOn, as a firmware takes longer than its
// runner does to see the reset. It tells the test which step the monitor waits at and which typing the console last
// took, by which a command that was sent before that typing in the recording, and is not sent now, is seen to be
// missing.
func (f *Fake) play(path string, run int) {
	file, err := os.Open(path)
	if err != nil {
		os.Exit(9)
	}
	rec, err := ReadRecording(file)
	file.Close()
	if err != nil {
		os.Exit(9)
	}
	steps := rec.Steps
	if run > 0 {
		if steps = rec.Run(run); steps == nil {
			os.Exit(9)
		}
	}
	r := bufio.NewReader(f.qmp)
	id := 0
	// waits tells the test of the next command from step i on that the monitor waits for, before it answers the last.
	waits := func(i int) {
		for i < len(steps) && steps[i].To == nil {
			i++
		}
		if i == len(steps) {
			f.say(map[string]any{"waitsAt": i})
			return
		}
		f.say(map[string]any{"waitsAt": i, "command": string(steps[i].To)})
	}
	waits(0)
	go func() {
		for i, s := range steps {
			switch {
			case s.Console != "":
				f.write(f.con, s.Console)
			case bytes.Contains(s.From, []byte(`"event":"RESET"`)):
				<-f.goOn
			case s.Typed != "":
				got := make([]byte, len(s.Typed))
				if _, err := io.ReadFull(f.con, got); err != nil {
					select {}
				}
				if string(got) != s.Typed {
					f.say(map[string]any{"mismatch": string(got)})
					os.Exit(3)
				}
				f.say(map[string]any{"typedAt": i})
			}
		}
		select {}
	}()
	go func() {
		for i, s := range steps {
			switch {
			case s.From != nil:
				f.write(f.qmp, withID(s.From, id)+"\r\n")
			case s.To != nil:
				line, err := r.ReadBytes('\n')
				if err != nil {
					select {}
				}
				got, gotID := normalise(line)
				if !bytes.Equal(got, s.To) {
					f.say(map[string]any{"mismatch": string(line)})
					os.Exit(3)
				}
				id = gotID
				waits(i + 1)
			}
		}
		for {
			if _, err := r.ReadBytes('\n'); err != nil {
				select {}
			}
			f.say(map[string]any{"mismatch": "more than recorded"})
			os.Exit(3)
		}
	}()
}

// normalise is a message with its id left out, written the one way every message is, and the id.
func normalise(line []byte) ([]byte, int) {
	var m map[string]json.RawMessage
	if json.Unmarshal(line, &m) != nil {
		return nil, 0
	}
	var id int
	_ = json.Unmarshal(m["id"], &id)
	delete(m, "id")
	b, _ := json.Marshal(m)
	return b, id
}

// withID is a recorded message as QEMU would have sent it: an answer with the id of the command, an event with a time.
func withID(msg json.RawMessage, id int) string {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(msg, &m)
	if _, ok := m["event"]; ok {
		m["timestamp"] = json.RawMessage(`{"seconds": 1, "microseconds": 2}`)
	}
	if _, ok := m["return"]; ok {
		m["id"] = json.RawMessage(fmt.Sprint(id))
	}
	if _, ok := m["error"]; ok {
		m["id"] = json.RawMessage(fmt.Sprint(id))
	}
	b, _ := json.Marshal(m)
	return string(b)
}
