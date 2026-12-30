# Architecture

libhootl is a set of packages, and no framework. A program takes the ones that it needs, and gets few others with them. The
[README](../README.md) has what each is for. This page says how they are ordered, and which one to take where two look alike.

## The groups

| Directory | What is in it | What it knows of hardware |
|---|---|---|
| `clock` | The time, as a value | Nothing |
| `files`, `net`, `process` | What a program does with its operating system | Nothing, but for `net/rmcp`: IPMI's protocol over a network |
| `cli`, `api` | How people and programs operate a program | Nothing |
| `redact` | Secrets, and how to keep them out of what is written | Nothing |
| `redfish` | The rules of Redfish, and what DMTF publishes | A standard, never a machine |
| `pcie`, `qemu` | Devices for a virtual machine, and the control of QEMU | How a kind of device behaves, never which device a machine has |
| `testing` | Help for tests | Nothing |
| `examples` | A small program that is built on the others | |

What a certain machine has, says or gets wrong is not here. That is data, and [roost](https://github.com/sineferro/roost) has the
form of it.

## Who may import whom

- `clock` imports no other package of the module, and what waits as a part of a simulation or for a peer takes a `clock.Clock`.
- `api/endpoint` is the top. It puts tokens, certificates, a listener and a server together, so that a program does not have to.
- `redfish` does not import `redfish/dmtf`, because its rules hold without the data, which is large.
- `pcie/vfiouser` imports `pcie/configspace`, and not the other way round. A configuration space can be tested without a
  protocol.
- Test helpers are imported by tests, and by one another.
- Large outside modules have few packages that may import them: huma only `api/operator`, Cobra only `cli/program`. The example
  imports both, as a program does.

The table in [repository_test.go](../repository_test.go) has every import of this module, and of the large outside modules, that
is allowed. A package without an entry fails the test, and so does an entry that nothing needs.

## Which one to take

### To read JSON

| You have | Take |
|---|---|
| A document of your own that is small and trusted | `encoding/json` |
| A document from a device or a file, whose members you know | `files/jsonwalk`, which limits each value |
| A document that somebody else defines, in which you look for something or change a part | `files/jsondoc`, which keeps the bytes |
| The body of a Redfish resource | `redfish`, which is built on `jsondoc` |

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
| Another small HTTP API | `net/httpserver`, with `net/listen` for the address |
| HTTP exactly as some device does | `net/wire`. The limit on a body that a client sends, and the time for it, are yours to set |
| A protocol of your own on a socket of this computer | `net/unixsocket`, and `listen.Accept` for the loop |

### To hide a secret

`redact/credential` has `Scrub` for a secret that is long enough to be found anywhere, and `Common` for one such as `admin`, which
is a word too. Take `IsCommon` to tell. A `Key` is for a later run that no longer has the secret.

### To test what waits

See [tests of code that waits](guides/tests.md).
