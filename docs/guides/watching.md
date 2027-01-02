# Learn how a program ended

A program that crashes in a container leaves a text on its stderr, and often nobody reads it. With `process/watch` the program
tells a URL how it ended: by itself, with an error, by a crash or without a word. It can also tell a
[Sentry](#errors-to-a-sentry) of the program's errors. All is off unless a variable of the environment asks for it.

## In the program

The main function ends with `watch.Run`. It gets the program's name, its version stamp, and what the main function would have
done, which returns the exit code and the error:

```go
func main() {
	os.Exit(watch.Run("lamp", stamped, func() (int, error) { return program.Main(root(), stamped), program.Failure() }))
}
```

A program without `cli/program` returns its own code and error. One that calls `group.Reaper` does so before `watch.Run`.
Add `watch.Help("lamp")` to the help of the root command.

## The switches

The names begin with the name of the program, in capitals, with `_` for `-`. An empty variable counts as not given. A wrong
value ends the program at its start with exit code 2, and the error names the variable, never the value. The program takes the
variables out of its environment, so no process that it starts gets them.

| Variable | Holds |
|---|---|
| `LAMP_TELL` | The URL that is told, as `https://above:7443/v0/ended?enclosure=gpu-1`. `http://` only for a loopback address |
| `LAMP_TELL_TOKEN` | The bearer token for it, of 16 or more printable characters. It goes with `LAMP_TELL` |
| `LAMP_TELL_CA` | A PEM file to trust for that URL, in place of what the system trusts |
| `LAMP_SENTRY_DSN` | The DSN of a Sentry, which is told of [the errors](#errors-to-a-sentry). `http://` only for a loopback address |
| `LAMP_SENTRY_ENVIRONMENT` | `program` (also if not given), `lab` or `test` |
| `LAMP_PROFILES` | `yes`: [profiles](program.md#profiles-of-a-running-program) on the operator API. Nothing is told to anybody |

`SENTRY_DSN` without a program's name is never read: where it is set, it is usually meant for another program.

## What is told

A `POST` with the body of [`api/ended`](../../api/ended/ended.go), answered with 204. The name of the instance is in the URL,
which whoever starts the program makes up.

| The program | `reason` | `code` | `error` and `stack` |
|---|---|---|---|
| Returned 0, also after a signal to end | `done` | 0 | Which of the two it was is not known |
| Returned another code | `failed` | The code | The error |
| Panicked, also in a goroutine | `crashed` | 2 | The first line and the crash text |
| Met a fatal error of Go, such as a concurrent write of a map | `crashed` | 2 | The stacks. Go writes the words to stderr alone |
| Got SIGQUIT or SIGABRT | `crashed` | 2 | `SIGQUIT: quit` and the stacks |
| Got SIGKILL, a second signal to end, or called `os.Exit` itself | `killed` | None | Nothing: it ended without a word |

With `GOTRACEBACK=crash` a crash ends by a signal, and no code is told. `memoryKills` is how many processes the kernel ended for
lack of memory in the program's cgroup while it ran. They need not be this one. It is known on Linux with cgroup version 2.

Any small server can take the message:

```go
http.HandleFunc("POST /v0/ended", func(w http.ResponseWriter, r *http.Request) {
	var e ended.Ended
	if r.Header.Get("Authorization") != "Bearer "+token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if err := json.UnmarshalRead(http.MaxBytesReader(w, r.Body, 64<<10), &e); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	log.Printf("%s %s: %s %s", r.URL.Query().Get("enclosure"), e.Program, e.Reason, e.Error)
	w.WriteHeader(http.StatusNoContent)
})
```

The same `id` may come twice.

## Errors to a Sentry

A DSN switches it on, and says where to:

```sh
LAMP_SENTRY_DSN=https://KEY@sentry.example.com/7 lamp serve
```

A line on stderr at the start names the host. To try it, send the program SIGQUIT, which ends it with a crash.

A program that recovers from a panic and goes on tells of it in the deferred function. Without a DSN that does nothing:

```go
defer func() {
	if r := recover(); r != nil {
		caught.Panic(r)
	}
}()
```

What is an error:

| What | `type` of the event |
|---|---|
| A crash | `panic`, `nil pointer`, `index out of range`, `slice bounds`, `nil map`, `divide by zero`, `type assertion`, `closed channel`, `makeslice`, `fatal error` or `quit` |
| A panic that the program caught | As above, `handled`, once for each type and function, 16 in a run |
| The program returned code 5, an error that nobody gave a code | `internal error` |
| It was killed, and the kernel ended processes of its cgroup for lack of memory while it ran | `lack of memory` |

An end that somebody may have asked for is no error: code 0, another code, or a kill without that.

**Sent** is this and nothing else:

- a random ID, the time of the error, `platform` (`go`) and `level` (`fatal`, or `error` for what was caught);
- `release` as `lamp@v1.2.3`, `environment`, and the tags `program`, `goos`, `goarch` and `go` (its version);
- the type, and the function that the crash is of;
- the stack of the first goroutine, 64 frames at most: function, package, line, and the file's name behind the package;
- the fingerprint, by which Sentry groups: the type and the first function that is not of Go itself. The program is not in it,
  so a crash in a package that programs share is one issue. Without a stack it is the type and the program;
- what the protocol of Sentry needs: the name and version of Sentry's library, the time of sending in UTC, and the DSN.

**Never sent** are the words of a panic or an error, the values of arguments, environment variables, the command line, the name
of the computer or of a user, directories, the modules of the binary and the time zone. The words are in the program's own log,
and go to `LAMP_TELL`, which is yours. Sentry sees the address that a request comes from: its project has a setting to not
keep it.

Sending never delays or changes an end. The watcher does it, asks once, follows no redirect, and gives up after 5 s. It takes
`HTTPS_PROXY` and `NO_PROXY`.

## How it works, and what it costs

If a variable asks for it, the program starts its own binary again, as the watcher. One pipe goes to it: the program writes
what it returned, Go's runtime writes the crash text, and the end of the pipe is the end of the program. The watcher is in a
session of its own, in `/`, with no file of the program: what the program was handed as descriptor 3 or above, as by a shell or
flock, it closes as its first step. Its environment has `SSL_CERT_FILE`, `SSL_CERT_DIR`, `HTTPS_PROXY` and
`NO_PROXY` alone. The token reaches it by the pipe. It ignores SIGINT, SIGTERM and SIGHUP, and ends at most 5 s after the
program.

- **The end of the program waits for nothing,** and its exit code stays as it is; process 1 is the one case apart, see below. A
  watcher that is stopped gets only the part of a long crash text that the pipe holds.
- **A watcher that is killed** is not started again, and nobody is told. It stays a zombie until the program ends.
- **A message that cannot be delivered** is tried again for 5 s, and then lost. A refusal is not tried again.
- **A computer, pod or container that is gone** sends nothing. Only a question from outside finds that.
- **Memory:** the watcher runs the program's package initialisation again, and keeps what that takes.
- **macOS and the BSDs** are built and not tried. Their pipes may hold less of a long crash text, and a line over 512 bytes may
  be torn by a crash. There is no `memoryKills`.

## As process 1 of a container

The end of process 1 ends all others in its container, the watcher too. An init before the program ends when the program does.
Behind another init in a container (docker run --init, a shell) nobody is told: leave that init out. So a
program that is process 1, and that has something to tell, starts the watcher and then itself, with the same arguments, streams
and environment. Process 1 is then only an init:

- It hands on SIGTERM, SIGINT, SIGHUP, SIGQUIT, SIGUSR1 and SIGUSR2 to the program. Other signals do not reach it. A SIGHUP
  that it was started to ignore, as by nohup, stays ignored.
- With a terminal, as under `docker run -it`, the program runs in a process group of its own, in the foreground, so that Ctrl-C
  reaches it once. Ctrl-Z does not stop it, as without the switches: process 1 lets it go on at once.
- It reaps every process that is left to it.
- It ends with the program's exit code, or with 128 and the number of the signal that ended the program.
- After the program's end it waits for the watcher, 5 s at most, and for no other process. A program that cannot be told of so
  ends up to 5 s late.

The program is then not process 1, and costs one process more. With the switches off it is process 1, as ever. If the program
cannot be started again, it runs as process 1, says on stderr that nobody is told, and tells nobody. A file that was passed to
process 1 as descriptor 3 does not reach the program, as the pipe to the watcher takes that number.
