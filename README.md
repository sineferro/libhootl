# libhootl

Go packages for testing software that manages hardware, without the hardware. HOOTL is short for *hardware out of the loop*.

The [sineferro](https://www.sineferro.dev) projects are built on them, and each stands by itself.

It is v0: a minor version, such as v0.2.0 after v0.1.0, may break the programs that use it. Only the newest release is
supported.

It needs Go 1.27 and a unix system. CI runs the tests on Linux. For macOS, FreeBSD, NetBSD and OpenBSD, CI only builds
the packages and their tests, and does not run them.

## Documentation

Each package has a comment that says how to use it, and most have an example: `go doc github.com/sineferro/libhootl/clock`. Beyond
that there are guides, and pages about the whole.

- [A program and its API](docs/guides/program.md) goes through a small program that is built on the library.
- [Devices for a machine in QEMU](docs/guides/devices.md) says how to give a virtual machine a device of your own.
- [Tests of code that waits](docs/guides/tests.md) says how a test does without sleeping.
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
| `cli/program` | The frame of a command line on Cobra: exit codes and help that lists them, the version, the refusal of options that are given but empty, signals, shell completion |
| `cli/yamlfile` | Reads the YAML files that people write. Says what is wrong with a file and where, and refuses YAML that is easy to misread, such as 010 for 8 |

## An API

| Package | What it is for |
|---|---|
| `api/operator` | The HTTP API by which a person or a program operates a running program, on huma. It has tokens, also read-only ones, a fixed word for each refusal, acts that can be scheduled, and an OpenAPI document |
| `api/endpoint` | Opens the place where a program serves its operator API, from the values of its flags: address, tokens, certificate. Refuses what is not safe, with the shared exit codes, and says for the ready line where the API is |
| `api/gqlguard` | Answers GraphQL questions, on graph-gophers/graphql-go, and refuses one that goes too deep, visits too much or has too large an answer. Also the form of GraphQL over HTTP |
| `api/eventlog` | Keeps the newest events of a program under numbers. A client goes on from the last number that it has read, can wait for the next event, and is told when it has missed some |
| `api/validity` | Keeps the reasons why a run of a program is not valid. Each holds from the event that raised it until an operator who has read that event accepts it |

## Files

| Package | What it is for |
|---|---|
| `files/bounded` | Reads a file or a stream up to a limit. Input over the limit is an error. It never hangs on a pipe |
| `files/wholefile` | Writes a file completely or not at all, even if the program is killed or the power fails. Also inside an `os.Root` |
| `files/sealed` | Saves the state of a program in a file for a later run: written whole, readable only by its owner, with its kind, its version and a digest |
| `files/sealed/sealedtest` | Makes a test fail if the form of a state saved in gob or JSON has changed but its version has not |
| `files/dirlock` | Locks a directory, so that only one program at a time uses it. It never waits for the lock |
| `files/jsonwalk` | Reads a JSON document whose shape you know, one value at a time. The caller sets a limit for each value |
| `files/jsondoc` | Finds, checks and compares values in any JSON document by JSON pointer, and keeps its exact bytes. Also says which fault a broken document has |
| `files/secret` | Reads files of tokens, keys and logins, and refuses a file that other users can read. Makes a token if there is none yet |
| `files/reread` | Holds a value that may change while a program runs, such as a token in a file. If the new one is broken, the last good one stays |

## Programs that a program runs

| Package | What it is for |
|---|---|
| `process/group` | Runs a program together with everything it starts, and ends all of it together. It never kills a process that is not its own |

## Connections

| Package | What it is for |
|---|---|
| `net/wire` | Reads and writes HTTP/1.1 with every header line exactly as it was sent: order, case and duplicates. For a proxy that records, or a server that imitates a device |
| `net/rmcp` | IPMI over LAN, for a BMC or a remote console: reads and writes its datagrams, and encrypts and authenticates RMCP+ sessions |
| `net/rmcp/rmcptest` | A remote console for testing a server of IPMI over LAN. It can break the protocol on purpose |
| `net/httpserver` | Serves a small HTTP API until a context ends, and leaves nothing running. It limits connections and slow clients, and refuses plain text that other computers can reach |
| `net/listen` | Opens a listener at the `IP:PORT` or `unix:/path` that a user gives. It refuses addresses that other computers can reach, unless they are allowed |
| `net/tlscert` | Makes a self-signed certificate whose key exists only in memory. Reads the certificates in a file, and refuses broken or expired ones |
| `net/tlsfiles` | Configures the TLS of a server from files that may be renewed while it runs |
| `net/unixsocket` | Makes a unix socket, for connections or datagrams, that only its owner can open. It replaces one that a killed program left behind |

## Redfish

| Package | What it is for |
|---|---|
| `redfish` | The rules of Redfish for the bodies and URLs of a service: finds links, reads queries, does `$expand`, reads the properties that a PATCH sets |
| `redfish/dmtf` | What DMTF's schemas and messages say: whether a name is standard, whether a property is read-only, the text of a message. Has the data in it, and a program gets only what it asks for |
| `redfish/redfishtest` | The bodies of a complete Redfish service for tests: DMTF's example of a rack server |

## Secrets in what is written

| Package | What it is for |
|---|---|
| `redact/credential` | Replaces known secrets in texts and streams, also where JSON, HTML, a URL, base64 or hex changed how they are written. Knows which headers and names hold credentials |
| `redact/credential/credentialtest` | Makes the keys of `credential` cheap in tests, and counts its work |

## PCI Express

| Package | What it is for |
|---|---|
| `pcie/configspace` | Emulates the configuration space of a PCI Express function: registers, capabilities, product data, errors, virtual functions |
| `pcie/vfiouser` | Emulates a PCI device for a virtual machine in another process, over vfio-user. A device writes only its BARs, its resets and its work: the package handles the configuration space |

## QEMU

| Package | What it is for |
|---|---|
| `qemu/qmp` | Controls a running QEMU through its monitor: runs commands and receives events |

## Devices for a machine in QEMU

| Package | What it is for |
|---|---|
| `qemu/devices/espi` | Plays a server's chipset for an emulated AST2600 management controller, over its eSPI bus: power, resets, temperature, clock and flash. Needs the QEMU of [qemu-build](https://github.com/sineferro/qemu-build) |
| `qemu/devices/espi/espitest` | An emulated controller in memory, to test programs that use `espi` without a QEMU |
| `qemu/devices/i2c` | Plays sensors, EEPROMs, clocks and power parts on the I2C buses of an emulated controller. Can also read and write such a bus itself. Needs the same QEMU |
| `qemu/devices/ipmi` | Sends IPMI messages to an emulated controller, as the server that it manages does, over KCS or SSIF |

## Tests

These are for tests alone. `clock/clocktest`, `files/sealed/sealedtest`, `net/rmcp/rmcptest`, `qemu/devices/espi/espitest`,
`redact/credential/credentialtest` and `redfish/redfishtest` are beside what they are for.

| Package | What it is for |
|---|---|
| `testing/memnet` | A network in memory for tests in a bubble of `testing/synctest`. Connections are refused and reset as by TCP |
| `testing/await` | Waits for a value from a channel or for a text that a program writes, never for time |
| `testing/isolate` | Gives a test its own address, directory for sockets and server, and checks that it leaves no file open |
| `testing/update` | The flag `-update` for tests that can write the files they compare with. All packages of a test binary share it |
| `testing/reference` | Makes a test fail if a page in `docs/reference` differs from what the code generates |
| `testing/repocheck` | Checks rules of a repository: links and headings in its pages, which package may import which, licences of its sources |

## Licence

BSD-3-Clause, in `LICENSE`. The schema data in `redfish/dmtf` and the example service in `redfish/redfishtest/testdata` are from
DMTF's Redfish publications. They have their own BSD-3-Clause licence beside them: `redfish/dmtf/LICENSE-DMTF.md` and
`redfish/redfishtest/testdata/LICENSE.md`. A program that has data of `redfish/dmtf` in it must come with that licence too.

Redfish is a trademark of DMTF. This project is not affiliated with DMTF or endorsed by it.
