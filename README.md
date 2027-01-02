# libhootl

<img src="docs/libhootl.svg" alt="" width="150" align="right">

[![ci][ci badge]][ci]
[![Belfry Nightly][nightly badge]][nightly] [![release][release badge]][releases] [![tools][tools badge]][tools releases]

[ci badge]: https://github.com/sineferro/libhootl/actions/workflows/ci.yml/badge.svg?branch=main
[ci]: https://github.com/sineferro/libhootl/actions/workflows/ci.yml?query=branch%3Amain
[nightly badge]: https://github.com/sineferro/belfry/actions/workflows/nightly.yml/badge.svg?branch=main
[nightly]: https://github.com/sineferro/belfry/actions/workflows/nightly.yml?query=branch%3Amain
[release badge]: https://img.shields.io/github/v/release/sineferro/libhootl
[releases]: https://github.com/sineferro/libhootl/releases
[tools badge]: https://img.shields.io/github/v/release/sineferro/libhootl?filter=tools%2F*&label=Tools%20Release
[tools releases]: https://github.com/sineferro/libhootl/releases?q=tools%2F&expanded=true

Go packages for testing software that manages hardware, without the hardware. HOOTL is short for *hardware out of the loop*.

The [sineferro](https://www.sineferro.dev) projects are built on them, and each stands by itself.

It is v0: a minor version, such as v0.2.0 after v0.1.0, may break the programs that use it. Only the newest release is
supported.

It needs Go 1.27 and a unix system. CI runs the tests on Linux. For macOS, FreeBSD, NetBSD and OpenBSD, CI only builds
the packages and their tests, and does not run them. The packages that read files and descriptions of hardware also build for a
browser (`js/wasm`): the list is `BROWSER` in the [Makefile](Makefile).

## Documentation

Each package has a comment that says how to use it, and most have an example: `go doc github.com/sineferro/libhootl/clock`. Beyond
that there are guides, and pages about the whole.

- [A program and its API](docs/guides/program.md) goes through a small program that is built on the library.
- [Devices for a machine in QEMU](docs/guides/devices.md) says how to give a virtual machine a device of your own.
- [Tests of code that waits](docs/guides/tests.md) says how a test does without sleeping.
- [A release of a program](docs/guides/release.md) says how a project stamps, checks and describes what it releases.
- [A program in a workflow of GitHub](docs/guides/run-release.md) says how a job runs the program of a release beside its steps.
- [Where the time of tests goes](docs/guides/timings.md) says how a workflow draws a flame graph of its test runs, and tells
  a Sentry of the tests that failed.
- [Where the CPU time of tests goes](docs/guides/profile.md) says how a workflow draws their CPU profiles.
- [Architecture](docs/architecture.md) has the groups of packages, and which one to take where two look alike.
- [Design decisions](docs/design-decisions.md) has what the packages hold to, and why.
- [Implementation notes](docs/implementation-notes.md) has how the harder packages work, and what not to simplify.
- [Bounds](docs/bounds.md) has the limits.

## Time

| Package | What it is for |
|---|---|
| `clock` | The clock of a program, passed as a value: the real one, one that a test advances, or one that runs faster, slower or not at all |
| `clock/clocktest` | Clocks for tests of code that waits, with advice on which one to take |
| `clock/duration` | A length of time that is written as text, such as `1m30s`, in JSON, in files and in the queries of an API |

## A command line

| Package | What it is for |
|---|---|
| `cli/exitcode` | The exit codes that commands share, and the code of an error |
| `cli/program` | The frame of a command line on Cobra: help that lists the exit codes, the version, the refusal of options that are given but empty, signals, shell completion |

## An API

| Package | What it is for |
|---|---|
| `api/operator` | The HTTP API by which a person or a program operates a running program, on huma. It has tokens, also read-only ones, a fixed word for each refusal, acts that can be scheduled, and an OpenAPI document |
| `api/client` | Asks an operator API at the address that its program prints: token, TLS, limits of time and size, and a refusal as an error with its word. Each program has its own methods on it |
| `api/endpoint` | Opens the place where a program serves its operator API, from the values of its flags: address, tokens, certificate. Refuses what is not safe, with the shared exit codes, and says for the ready line where the API is |
| `api/gqlguard` | Answers GraphQL questions, on graph-gophers/graphql-go, and refuses one that goes too deep, visits too much or has too large an answer. Also the form of GraphQL over HTTP |
| `api/gqlcall` | The calls by which an operator API is asked in GraphQL, with the moment that an answer is of. Joins `api/operator` and `api/gqlguard` |
| `api/eventlog` | Keeps the newest events of a program under numbers. A client goes on from the last number that it has read, can wait for the next event, and is told when it has missed some |
| `api/driven` | The rules between a simulator and the program that drives it: numbers by which nothing is done twice, a parent that is missed, a time that goes by a line, a hold for snapshots of one instant |
| `api/validity` | Keeps the reasons why a run of a program is not valid. Each holds from the event that raised it until an operator who has read that event accepts it |
| `api/ended` | The message by which a program that has ended is told of: how it ended, its exit code, and the text of its crash |

## JSON

| Package | What it is for |
|---|---|
| `encoding/jsonwalk` | Reads a JSON document whose shape you know, one value at a time. The caller sets a limit for each value |
| `encoding/jsondoc` | Finds, checks and compares values in any JSON document by JSON pointer, and keeps its exact bytes. Also says which fault a broken document has |

## Names

| Package | What it is for |
|---|---|
| `encoding/numbered` | Reads the names that a person writes shortly with a range of numbers, such as `gpu{1..8}` or `row-{1,3..5}`, up to a number of them |

## Files

| Package | What it is for |
|---|---|
| `files/bounded` | Reads a file or a stream up to a limit. Input over the limit is an error. It never hangs on a pipe |
| `files/wholefile` | Writes a file completely or not at all, even if the program is killed or the power fails. Also inside an `os.Root` |
| `files/sealed` | Saves the state of a program in a file for a later run: written whole, readable only by its owner, with its kind, its version and a digest |
| `files/sealed/sealedtest` | Makes a test fail if the form of a state saved in gob or JSON has changed but its version has not |
| `files/dirlock` | Locks a directory, so that only one program at a time uses it. It never waits for the lock |
| `files/secret` | Reads files of tokens, keys and logins, and refuses a file that other users can read. Makes a token if there is none yet |
| `files/reread` | Holds a value that may change while a program runs, such as a token in a file. If the new one is broken, the last good one stays |
| `files/yamlfile` | Reads the YAML files that people write. Says what is wrong with a file and where, and refuses YAML that is easy to misread, such as 010 for 8 |

## Programs that a program runs

| Package | What it is for |
|---|---|
| `process/group` | Runs a program together with everything it starts, and ends all of it together. A reaper does so if the calling program is killed. It never kills a process that is not its own |
| `process/crash` | Reads the text of a crash of a Go program: its first line, what kind it is, and its stack without arguments and directories |
| `process/watch` | Tells somebody how a program ended, also by a crash or a kill: a second process of the same binary watches by a pipe, and process 1 of a container becomes a small init. Can tell a Sentry of the errors too. Off unless a variable of the environment asks for it |
| `process/caught` | Where a program that recovers from a panic tells of it: its kind and stack, each once, 16 in a run. Does nothing unless somebody asks |

## Connections

| Package | What it is for |
|---|---|
| `net/wire` | Reads and writes HTTP/1.1 with every header line exactly as it was sent: order, case and duplicates. For a proxy that records, or a server that imitates a device |
| `net/rmcp` | IPMI over LAN, for a BMC or a remote console: reads and writes its datagrams, and encrypts and authenticates RMCP+ sessions |
| `net/rmcp/rmcptest` | A remote console for testing a server of IPMI over LAN. It can break the protocol on purpose |
| `net/snmp` | An SNMP agent of versions 2c and 3, for a simulated device: Get, GetNext, GetBulk and Set, all or nothing |
| `net/iblink` | The packets and commands between a simulated InfiniBand port and its switch, each in a UDP datagram, in the format of the driver [pib](https://github.com/nminoru/pib) |
| `net/httpserver` | Serves a small HTTP API until a context ends, and leaves nothing running. It limits connections and slow clients, and refuses plain text that other computers can reach |
| `net/listen` | Opens a listener at the `IP:PORT` or `unix:/path` that a user gives. It refuses addresses that other computers can reach, unless they are allowed |
| `net/tlscert` | Makes a self-signed certificate whose key exists only in memory. Reads the certificates in a file, and refuses broken or expired ones |
| `net/tlsfiles` | Configures the TLS of a server from files that may be renewed while it runs |
| `net/unixsocket` | Makes a unix socket, for connections or datagrams, that only its owner can open. It replaces one that a killed program left behind |
| `net/sentry` | Tells a Sentry of one error, by Sentry's library, and sends nothing but what an allow list names |
| `net/sentry/sentrytest` | A Sentry for tests, which keeps every byte that it is sent |
| `net/tap` | Takes a tap interface that somebody made beforehand, and says for a person why it cannot. It never makes one. Linux only |

## IPMI

| Package | What it is for |
|---|---|
| `ipmi` | The numbers that the IPMI specification defines, with types: network functions, commands, privilege levels, LAN parameters, boot options. A request as bytes, and rows that match requests |
| `ipmi/records` | Sensor data records and FRU inventories: writes and reads their bytes, and converts readings |
| `ipmi/sel` | The records of the system event log |

The sessions over a network are in `net/rmcp`, and the way between a server and its own controller in `qemu/devices/inband`.

## Redfish

| Package | What it is for |
|---|---|
| `redfish` | The rules of Redfish for the bodies and URLs of a service: finds links, reads queries, does `$expand`, reads the properties that a PATCH sets, says which tags an `If-Match` names |
| `redfish/dmtf` | What DMTF's schemas and messages say: whether a name is standard, whether a property is read-only, the text of a message. Has the data in it, and a program gets only what it asks for |
| `redfish/service` | A small Redfish service that a simulator puts its resources into: logins, roles, actions, `$expand`, `$select`, ETags and DMTF's errors |
| `redfish/redfishtest` | The bodies of a complete Redfish service for tests, DMTF's example of a rack server, and a check that a body has only what its schema has |

## Secrets in what is written

| Package | What it is for |
|---|---|
| `redact/credential` | Replaces known secrets in texts and streams, also where JSON, HTML, a URL, base64 or hex changed how they are written. Knows which headers and names hold credentials |
| `redact/credential/credentialtest` | Makes the keys of `credential` cheap in tests, and counts its work |
| `redact/replace` | Puts other values in place of known ones in a text, in whatever notation, escapes or base64 they stand, and hides secrets. Tells where each stood and in what form, and writes others there later |
| `redact/textform` | Finds what shows by its form alone what it is: numbers of hardware, IP and e-mail addresses, runs of hex and base64, hashes of passwords, JSON web tokens |
| `redact/textpair` | Finds a value by the name beside it, as `password=x` in a log or an option of a command, also where the text is cut off or escaped |
| `redact/texturl` | Finds the parts of every URL in a text: hosts, logins, segments of paths and values of queries. Tells of a login also where a sign in the password seems to end the URL |
| `redact/textset` | Finds many known texts in a text at once, whole words or any, by one pass |

## The numbers of a card

| Package | What it is for |
|---|---|
| `hwid` | MAC addresses, GUIDs and UUIDs in every way that tools write them: reads the digits of one, by which two are compared, finds one in a text or all of them, writes it in the notation of another, says which GUIDs belong to a MAC address |

## Images of firmware

| Package | What it is for |
|---|---|
| `encoding/cpio` | cpio archives in the form newc, which a Linux kernel unpacks as its first root file system: reads and writes them without losing a field |
| `firmware/fdt` | Flattened device trees: finds them in an image, reads them, and changes them where they are, without another size |
| `firmware/ubootenv` | The variables that U-Boot keeps in flash: reads and writes them with their checksum, also where they are kept twice |

## PCI Express

| Package | What it is for |
|---|---|
| `pcie/pci` | The PCI functions of a computer as its operating system lists them: reads what `lspci` and sysfs say, joins such listings into a tree, and compares two trees |
| `pcie/configspace` | Emulates the configuration space of a PCI Express function: registers, capabilities, product data, errors, virtual functions |
| `pcie/vfiouser` | Emulates a PCI device for a virtual machine in another process, over vfio-user. A device writes only its BARs, its resets and its work: the package handles the configuration space |

## QEMU

| Package | What it is for |
|---|---|
| `qemu/child` | Runs a QEMU as a child, with its monitor and its console on inherited streams, and ends all that it started. It does not outlive the calling program, even if that is killed. Also the arguments for its streams and accelerators, and a buffer of the newest text of a console |
| `qemu/qmp` | Controls a running QEMU through its monitor: runs commands and receives events |
| `qemu/qemutest` | A fake QEMU for tests of what runs one: the test binary plays the monitor and the console as a script or a recording says, and a project adds its own devices |

## Devices for a machine in QEMU

| Package | What it is for |
|---|---|
| `qemu/devices/espi` | Plays a server's chipset for an emulated AST2600 management controller, over its eSPI bus: power, resets, temperature, clock, flash and messages either way. Needs the QEMU of [qemu-build](https://github.com/sineferro/qemu-build) |
| `qemu/devices/espi/espitest` | An emulated controller in memory, to test programs that use `espi` without a QEMU |
| `qemu/devices/i2c` | Plays sensors, EEPROMs, clocks and power parts on the I2C buses of an emulated controller. Can also read and write such a bus itself. Needs the same QEMU |
| `qemu/devices/inband` | Either end of the IPMI between a server and its controller. Sends messages to an emulated controller over KCS, BT or SSIF, or answers what an emulated server asks |
| `qemu/devices/inband/inbandtest` | A server in memory that asks, to test programs that answer IPMI without a QEMU |
| `qemu/devices/pldm` | Plays a device whose firmware an emulated controller can update, by PLDM over MCTP on an I2C bus. Needs the same QEMU |
| `qemu/devices/spi` | Plays a part with registers, such as a CPLD, on an SPI bus of an emulated controller, from a description of its registers and commands. Needs a later build of the same QEMU |

## Tests

These are for tests alone. `clock/clocktest`, `files/sealed/sealedtest`, `net/rmcp/rmcptest`, `qemu/devices/espi/espitest`,
`qemu/devices/inband/inbandtest`, `redact/credential/credentialtest` and `redfish/redfishtest` are beside what they are for.

| Package | What it is for |
|---|---|
| `testing/memnet` | A network in memory for tests in a bubble of `testing/synctest`. Connections are refused and reset as by TCP |
| `testing/await` | Waits for a value from a channel or for a text that a program writes, never for time |
| `testing/isolate` | Gives a test its own address, directory for sockets and server, and checks that it leaves no file open |
| `testing/update` | The flag `-update` for tests that can write the files they compare with. All packages of a test binary share it |
| `testing/reference` | Makes a test fail if a page in `docs/reference` differs from what the code generates |
| `testing/repocheck` | Checks rules of a repository: links and headings in its pages, which package may import which, licences of its sources, that `make check` runs what its GitHub workflows run, that one job judges how all others ended |

## For a release

These are no packages. A project runs them from the version of this module that its `go.mod` names.

| What | What it is for |
|---|---|
| `cmd/release` | The tool `go tool release`: checks a program before it is released, and prints the licences of all that is in it |
| `scripts/version.sh` | Prints the version of a project's source, from git or in an archive that git made, to stamp into a program |

## Programs for images of firmware

[tools/](tools/README.md) has small programs that look into an image of firmware and change it, such as the variables of U-Boot.
They are a module of their own, `github.com/sineferro/libhootl/tools`, so who uses the library gets none of what they are built
with.

## For a workflow of GitHub

| What | What it is for |
|---|---|
| `actions/run-release` | An action: fetches the program of a release, checks it, and runs it for the steps after it until the job ends |
| `actions/timings` | An action: draws a flame graph of where the time of the tests of a run went, and lists the slowest |
| `actions/profile` | An action: draws a flame graph of the CPU profiles of a run, and says which functions grew |
| `cmd/timings` | The command that `actions/timings` and `actions/profile` run. It also keeps the events of `go test -json` in a file, and shows them as text |

## Licence

BSD-3-Clause, in `LICENSE`. The schema data in `redfish/dmtf` and the example service in `redfish/redfishtest/testdata` are from
DMTF's Redfish publications. They have their own BSD-3-Clause licence beside them: `redfish/dmtf/LICENSE-DMTF.md` and
`redfish/redfishtest/testdata/LICENSE.md`. A program that has data of `redfish/dmtf` in it must come with that licence too.

Redfish is a trademark of DMTF. This project is not affiliated with DMTF or endorsed by it.
