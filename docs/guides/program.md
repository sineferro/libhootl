# A program and its API

This guide goes through [examples/lamp](../../examples/lamp), a small program that is built on the library. It simulates the lamps
of a house: a person writes a file with the rooms, starts the program, and switches the lamps by an API. A lamp goes off by itself
after a while. A simulator of something more useful has the same parts.

Run it from the root of the repository:

```
$ go run ./examples/lamp serve --token-file /tmp/lamp.token --state /tmp/lamp.state examples/lamp/lamp.yaml
{"api":"http://127.0.0.1:40613","tokenFile":"/tmp/lamp.token"}
```

In another terminal, with the address that it printed:

```
$ curl -H "Authorization: Bearer $(cat /tmp/lamp.token)" --json '{"room": "hall", "on": true}' \
    http://127.0.0.1:40613/v0/lamp/switch
$ curl -H "Authorization: Bearer $(cat /tmp/lamp.token)" http://127.0.0.1:40613/v0/lamps
[{"room":"hall","on":true},{"room":"kitchen","on":false}]
```

## The command line

[main.go](../../examples/lamp/main.go) makes its commands with Cobra and gives them to `program.New`. `program.Main` runs them. It
ends the context of a command at a signal, and gives each error an exit code. An error without one is 5, an internal error. So the
command says which errors are the user's: `exitcode.Usage.Of(err)` makes one a 2. A command that returns `ctx.Err()`
after a signal ends with "interrupted" and 130.

Its `main` ends with `watch.Run` around `program.Main`, so that [a URL can learn how it ended](watching.md), if `LAMP_TELL` asks
for that.

`program.NoneEmpty` refuses an option that is given but empty. A script that writes `--state "$STATE"` and has not set the
variable would otherwise lose its state without a word.

`program.Exits` puts the codes into the help of the command, where somebody who writes a script looks for them.

## The file

`yamlfile.ReadFile` reads the file into a struct. Try a mistake in it:

```
$ sed 's/rooms/room/' examples/lamp/lamp.yaml > /tmp/bad.yaml; go run ./examples/lamp serve /tmp/bad.yaml
lamp serve: /tmp/bad.yaml has an unknown field: line 3: /room: the valid keys are apiVersion, kind, offAfter, rooms
```

`duration.Duration` reads the `30m`.

## The place of the API

`endpoint.Open` takes what the user gave with the flags: an address, a file for the token. It makes the token if there is none,
and refuses what is not safe, such as an address that other computers can reach without a certificate. Open the place before the
slow part of a start, so that a mistake shows at once.

When everything is ready, the program prints one line of JSON with `server.Ready()`. Whoever started the program waits for that
line and reads the address in it. So the program can take any free port, and nobody has to guess when it is up.

## Profiles of a running program

Where does a program that serves spend its time, and what does it hold? With `Config.Profiles` the place of the API also serves
Go's profiles at `/debug/pprof/`, before your own handler. It is off unless asked for. A program gives its switch, which
`process/watch` reads: `LAMP_PROFILES=yes`, named after the program. It is one line, as the example has it:

```go
at.Profiles = watch.Profiles()
```

A profile may show what is in memory, so only the token that may do everything gets one: a token that may only read gets 403.
An API without tokens gives them to all who can open its socket. The command line, `/debug/pprof/cmdline`, is not served.
`watch.Help` names the switch, so give the line to a program that shows that help.

`go tool pprof` sends no token, so fetch the profile first:

```
curl -H "Authorization: Bearer $TOKEN" "$API/debug/pprof/profile?seconds=30" -o cpu.pb.gz
go tool pprof -http : cpu.pb.gz
```

The memory that is in use is at `/debug/pprof/heap`, and the stacks of all goroutines at `/debug/pprof/goroutine?debug=2`.

## The calls

`operator.New` takes the list of the calls. `Gives` is for a call that answers something, `Does` for one that only acts, and
`Changes` for the events. Each says what it refuses and with which word. If a call and its types do not fit together, `New`
panics, which the first test finds.

An error that no call has a word for goes to `Config.Refuse`. The example logs it there. Without that, nobody learns why a client
got a 500.

A client that wants to know what happens asks `/v0/events?after=0&wait=1m`. It gets the next event as soon as there is one, and
goes on from its number.

## The simulation

[house.go](../../examples/lamp/house.go) has the lamps. It knows neither HTTP nor the command line. Two things in it are worth
copying:

- It takes a `clock.Clock` and arms its timers there. The program gives it `clock.Real()`, and a test a `clock.Driven`.
- It saves a change before it makes it, with `sealed.Format`. A client that was told of a change then finds it in the next run,
  also if the program is killed in between.

## The tests

[main_test.go](../../examples/lamp/main_test.go) has tests of three kinds. The first are of the simulation alone, and advance 30
minutes in no time. `TestSavedForm` fails when the type of the saved state has changed and its version has not. `TestServe` runs
the whole program by `program.Run`, reads the line that it prints, and talks to its API. Most tests of a program should be like
the first. [Tests of code that waits](tests.md) says more.

## What a larger program adds

- A clock whose speed the operator sets: `clock.Scaled`.
- Acts that the operator schedules for later: `operator.Act` and `operator.Schedules`.
- Tokens that may only read: `Config.ReadOnly` of `operator`, `ReadTokenFile` of `endpoint`, and `Call.Readers` of each call that
  is open to them.
- A package for the programs that ask it, with a method for each call: `api/client`.
- Questions in GraphQL about what hangs on what: `gqlcall.Calls`, with a schema of `api/gqlguard`.
- Another program that drives it, step by step or by a line of time: `api/driven`.
- The document of the API and the help of the commands as pages: `testing/reference` keeps them equal to the code.
- Other programs that it starts and ends: `process/group`. If they have to end with yours on every system, call `group.Reaper`
  first in `main`.
