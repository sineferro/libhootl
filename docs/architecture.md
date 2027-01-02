# Architecture

libhootl is a set of packages, and no framework. A program takes the ones that it needs, and gets few others with them. The
[README](../README.md) has what each is for. This page says how they are ordered, and which one to take where two look alike.

## The groups

| Directory | What is in it | What it knows of hardware |
|---|---|---|
| `clock` | The time, as a value | Nothing |
| `encoding` | Forms of data that programs share: JSON, ranges of names, and cpio archives | Nothing |
| `files`, `net`, `process` | What a program does with its operating system | Nothing, but for three protocols: IPMI's over a network in `net/rmcp`, SNMP in `net/snmp`, and that of InfiniBand's cable in `net/iblink` |
| `cli`, `api` | How people and programs operate a program | Nothing |
| `ipmi` | The numbers and records of IPMI, and their bytes | A standard, never a machine |
| `hwid` | The notations of MAC addresses, GUIDs and UUIDs | Standards, and how makers of cards make a GUID from a MAC address, never a machine |
| `firmware` | What is in an image of flash memory | Formats that many boot loaders and kernels share, never what a certain image has |
| `redact` | Secrets, and how to keep them out of what is written | Nothing |
| `redfish` | The rules of Redfish, and what DMTF publishes | A standard, never a machine |
| `pcie`, `qemu` | Devices for a virtual machine, the control of QEMU, and how a computer lists its PCI functions | How a kind of device behaves, never which device a machine has |
| `testing` | Help for tests | Nothing |
| `tools` | Programs for images of firmware, as a [module of their own](../tools/README.md) | What `firmware` knows |
| `cmd`, `scripts` | What a project runs to release a program and to time its tests | Nothing |
| `actions` | What a workflow of GitHub uses | Nothing |
| `examples` | A small program that is built on the others | |

What a certain machine has, says or gets wrong is not here. That is data, and [roost](https://github.com/sineferro/roost) has the
form of it.

## Who may import whom

- `clock` imports no other package of the module, and what waits as a part of a simulation or for a peer takes a `clock.Clock`.
- `api/endpoint` is the top. It puts tokens, certificates, a listener and a server together, so that a program does not have to.
  It can serve Go's profiles there too, to the token that may do everything.
- `api/client` does not import `api/operator`, so that who only asks an API gets no huma. `api/driven` knows neither.
- `api/gqlcall` joins `api/operator` and `api/gqlguard`, which do not know each other. An API without questions gets no GraphQL.
- `redfish` does not import `redfish/dmtf`, because its rules hold without the data, which is large. `redfish/service` imports
  both: its errors are DMTF's messages.
- `pcie/vfiouser` imports `pcie/configspace`, and not the other way round. A configuration space can be tested without a
  protocol.
- `ipmi` imports nothing of the module. `net/rmcp` and `qemu/devices/inband` carry its requests, each its own way, and take
  their types from it. `ipmi/records` and `ipmi/sel` are apart, as most programs that carry requests read no record.
- `pcie/pci` and `pcie/configspace` do not import each other. One is what an operating system says of all functions, the other the
  registers of one function.
- Test helpers are imported by tests, and by one another.
- Large outside modules have few packages that may import them: huma only `api/operator` and
  `api/gqlcall`, Cobra only `cli/program`. The example
  imports both, as a program does, and `cmd/release` and `cmd/timings` import Cobra.

`actions/run-release` is no Go. It knows how a project of `scripts/version.sh` publishes its programs, and how GitHub runs an
action. It knows nothing of the program: what that is told, and what its ready line means, is up to who uses the action. The
action of a project, such as tyto's, is a composite one with it as a step, and names it by the commit of a release of this module.
`internal/playaction` plays GitHub's runner for the tests of all of them.

`actions/timings` is a composite action: it fetches the jobs and test output of the run and has `cmd/timings`, of its own
revision, write where the time went. What reads, writes and draws is `internal/timings`, which only the command needs.
The command also tells a Sentry of the tests that failed, by `net/sentry`, if one is given. `actions/profile` is another such
action, for CPU profiles, which `go tool pprof` reads and the same command writes. Neither action draws: `timings draw`
makes a page from such a file by hand.

The table in [repository_test.go](../repository_test.go) has every import of this module, and of the large outside modules, that
is allowed. A package without an entry fails the test, and so does an entry that nothing needs.

## Which one to take

### To read JSON

| You have | Take |
|---|---|
| A document of your own that is small and trusted | `encoding/json` |
| A document from a device or a file, whose members you know | `encoding/jsonwalk`, which limits each value |
| A document that somebody else defines, in which you look for something or change a part | `encoding/jsondoc`, which keeps the bytes |
| The body of a Redfish resource | `redfish`, which is built on `jsondoc` |

### To speak IPMI

| You are | Take |
|---|---|
| A console or a controller on a network | `net/rmcp` for the sessions, `ipmi` for what is in them |
| The server of a controller that QEMU emulates | The types `KCS`, `BT` and `SSIF` of `qemu/devices/inband` |
| The controller of a server that QEMU emulates | `Serve` of `qemu/devices/inband` |

### To write a file

| It is | Take |
|---|---|
| The state of the program, for its next run | `files/sealed`: a digest and a version, and written whole |
| Any other file that nobody may find half written | `files/wholefile` |
| A file that is made again after a crash | `os.Rename` of a finished one. It is faster, as nothing waits for the disk |

`files/dirlock` is for a directory with several files that belong together. It keeps a second program out.

### To serve

| You serve | Take |
|---|---|
| The API by which your program is operated | `api/operator` for the calls, `api/endpoint` for the place |
| Questions in GraphQL beside that API | `api/gqlcall`, with a schema of `api/gqlguard` |
| Another small HTTP API | `net/httpserver`, with `net/listen` for the address |
| The Redfish of a simulated controller, with resources that the program makes | `redfish/service`, served by `net/httpserver` with TLS |
| HTTP exactly as some device does | `net/wire`. The limit on a body that a client sends, and the time for it, are yours to set |
| A protocol of your own on a socket of this computer | `net/unixsocket`, and `listen.Accept` for the loop |

### To run a program

| It is | Take |
|---|---|
| A QEMU | `qemu/child`: with a monitor and a console, and it ends with your program on every system |
| Any other program | `process/group`: what it started ends with it. You choose what becomes of it if your program is killed |

`qemu/child` runs its QEMU by `process/group`, and adds what only a QEMU has: the streams of its monitor and its console, and an
end in the right order, so that the last words of the console are read. With `process/group` you choose between three ends.
For the network of a QEMU, `net/tap` takes a tap of this computer, or says whether QEMU will get it.

`qemu/qemutest` tests what runs a QEMU without one. Its `Player` is where a project adds the devices that its QEMU has.
`Killed` needs nothing, and ends the program itself, on Linux only. `Reaped` ends all that it started, on every system, and your
program calls `group.Reaper` first in its `main`. `Left` is for a program that notices by itself.

### To learn how your program ended

`process/watch` is the other way round from `process/group`: it is not about what your program starts, but about your program
itself. A second process of the same binary learns how it ended and tells a URL, as [the guide](guides/watching.md) has it. Only
as process 1 of a container is there a parent: a small init, without which the second process would end with the program.
`process/crash` reads the text of a Go crash, and `api/ended` is the message, for who takes it.
If a Sentry is asked for, the watcher tells it of the errors by `net/sentry`, also of the panics that the program recovers from
and tells `process/caught` of.

### To hide a secret

`redact/credential` has `Scrub` for a secret that is long enough to be found anywhere, and `Common` for one such as `admin`, which
is a word too. Take `IsCommon` to tell. A `Key` is for a later run that no longer has the secret.

`redact/textpair` is for a secret that nobody gave you: it finds a value by the name beside it.
`redact/texturl` finds one by its place in a URL: a password, or the value of a query. It gives the hosts and paths too, as a name
or a token may stand there. What of these is a secret, and what to write for it, the program decides. It has to do something about
a part that is `Unclear` too: hide it, or tell a person.

`redact/textform` finds what needs no name beside it, as a MAC address or the hash of a password does not. A name or a serial
number looks like any other word, and for these you need their values.

`redact/textset` only finds. It is for very many texts that are no secrets by themselves, such as names and serial numbers, where
the program decides what to write for each.

`redact/replace` puts these together. Take it for a text that is to be shared and still read as one of a machine: it writes other
values in place of the ones that you give it, in the notation that it finds them in, and hides the secrets.

### To test what waits

See [tests of code that waits](guides/tests.md).
