# Learn how a program ended

A program that crashes in a container leaves a text on its stderr, and often nobody reads it. With `process/watch` the program
tells a URL how it ended: by itself, with an error, by a crash or without a word. All is off unless a variable of the
environment asks for it.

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
| `LAMP_SENTRY_DSN` | The DSN of a Sentry. It is taken and checked; nothing is sent to it yet |
| `LAMP_SENTRY_ENVIRONMENT` | `program`, `lab` or `test` |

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

## How it works, and what it costs

If a variable asks for it, the program starts its own binary again, as the watcher. One pipe goes to it: the program writes
what it returned, Go's runtime writes the crash text, and the end of the pipe is the end of the program. The watcher is in a
session of its own, in `/`, with no file of the program. Its environment has `SSL_CERT_FILE`, `SSL_CERT_DIR`, `HTTPS_PROXY` and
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

The end of process 1 ends all others in its container, the watcher too. An init before the program, such as that of
`docker run --init`, ends with the program and does not help. So a program that is process 1, and that has something to tell,
starts the watcher and then itself, with the same arguments, streams and environment. Process 1 is then only an init:

- It hands on SIGTERM, SIGINT, SIGHUP, SIGQUIT, SIGUSR1 and SIGUSR2 to the program. Other signals do not reach it.
- It reaps every process that is left to it.
- It ends with the program's exit code, or with 128 and the number of the signal that ended the program.
- After the program's end it waits for the watcher, 5 s at most, and for no other process. A program that cannot be told of so
  ends up to 5 s late.

The program is then not process 1, and costs one process more. With the switches off it is process 1, as ever. If the program
cannot be started again, it runs as process 1, says on stderr that nobody is told, and tells nobody. A file that was passed to
process 1 as descriptor 3 does not reach the program, as the pipe to the watcher takes that number.
