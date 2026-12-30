# Tests of code that waits

A test that sleeps is slow on an idle computer and fails on a busy one. With these packages a test needs no sleep. Which one it
takes depends on what the code waits for.

## First try a bubble

`testing/synctest` of the standard library runs a test in a bubble, where time goes on by itself once all goroutines are blocked.
The code takes `clock.Real()` there, and an hour is over at once. Nothing of this library is needed.

A bubble does not work with real sockets, with other processes and with files that block. For a socket, this library
has `testing/memnet`, a network in memory that can be used in a bubble.

## A clock that the test advances

If the code cannot run in a bubble, or the test wants to say when time passes, give the code a `clock.Driven`:

```go
c := clock.NewDriven(start)
go ring(c, time.Hour) // the code under test
if err := c.BlockUntil(1, 10*time.Second); err != nil {
	t.Fatal(err)
}
c.Advance(time.Hour)
```

`BlockUntil` is the line that is easily forgotten. Without it the test may advance before the code has armed its timer. The timer
is then armed too late, never fires, and the test hangs, on a busy computer only.

Advancing by an hour fires all timers of that hour in their order. But a goroutine that waits for a timer runs only when the
scheduler lets it. If it arms its next timer after the first one has fired, wait and advance once for each.

| The test needs | Take |
|---|---|
| To wait for a certain timer, among several | `clocktest.Spy` |
| To know that the code has received the timer, and not only that it fired | `clocktest.ByHand` |
| The time to move between a look of the code at the clock and the timer that it arms next | `clocktest.Stepping` |
| The code to run at another date | `clocktest.Shifted` |

## Something real

With real sockets, files or processes, wait for what they do:

- `await.Within` waits for a value from a channel, and `await.Output` for a text that a program writes. Both give up after a
  minute, and then print all goroutines. The minute is for a test that hangs. No test should come near it.
- `isolate` has an address and a directory for the test alone, so that tests can run at the same time.
- `isolate.LeavesNoFileOpen` finds a connection or a file that the code has forgotten to close.

## If a test fails now and then

It has found a race, in itself or in the code. Do not run it again until it passes. Run it alone and often, on few processors:

```
go test -run '^TestTheOne$' -count=500 -cpu 1,2 ./the/package
```

Mostly it waits for the wrong thing: for a timer that somebody else has armed, for a file that is there but not complete, or for a
line in a log that is written before the event and not after it.
