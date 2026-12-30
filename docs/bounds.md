# Bounds

The limits that the packages hold their input to, and what happens past them. [Design decisions](design-decisions.md#input) say
why there are any. A limit that the caller gives, as to `files/bounded` or `files/jsonwalk`, is not here.

A constant with a small letter cannot be read by a program, and is found in the sources of its package. A test compares this page
with the constants.

## HTTP

A message that is read by `net/wire` fails with `ErrMalformed` past the first four limits, a body with
`bounded.ErrTooLong`, and a request that takes too long with `ErrTimeout`.

| What | At most | Constant |
|---|---|---|
| A line of a head | 64 KiB | `wire.maxLine` |
| A head, and the trailers after a body | 1 MiB | `wire.maxHead` |
| Headers in one head | 256 | `wire.maxHeaders` |
| Interim answers before the final one | 8 | `wire.maxInterim` |
| The body of an answer, unless `Client.MaxBody` says otherwise | 64 MiB | `wire.defaultMaxBody` |
| A request and its answer, unless `Client.Timeout` says otherwise | 1 min | `wire.defaultTimeout` |

The body of a request that a server reads with `net/wire`, and one that `RelayResponse` passes on, have no limit here, and no
limit of time. Read them with `files/bounded`, and set a deadline on the connection.

`net/httpserver` closes the connection past a limit of time. A client over their number waits until another leaves, and a head
that is too large is answered with 431.

| What | At most | Constant |
|---|---|---|
| Connections, unless `Config.Clients` says otherwise. Half of them may wait by `MayWait` | 64 | `httpserver.defaultClients` |
| The head of a request | 64 KiB | `httpserver.maxHeader` |
| The time for a head, and for a TLS handshake | 10 s | `httpserver.headerIn` |
| The time for a whole request | 1 min | `httpserver.readIn` |
| The time without a request | 30 s | `httpserver.idleFor` |
| The time in which a client reads nothing of its answer | 1 min | `httpserver.stuckFor` |

## An API

| What | At most | Constant | Past it |
|---|---|---|---|
| The body of a call, unless `Call.Size` says otherwise | 64 KiB | `operator.usualBody` | 413 `too-large` |
| The time for a body | 30 s | `operator.bodyIn` | 408 `too-late` |
| The time that a client may wait for an event | 1 min | `eventlog.maxWait` | `ErrWait` |
| Events in one answer, if the client does not say | 1000 | `eventlog.usual` | The client asks again |
| The time that calls may still run when the program ends | 2 s | `endpoint.grace` | Their connections are closed |

A question in GraphQL is refused as a whole, with `ErrDeep` for the first of these and `ErrMuch` for the others. The size of an
answer is given to `New`.

| What | At most | Constant |
|---|---|---|
| Fields within one another | 16 | `gqlguard.MaxDepth` |
| Fields, each fragment counted where it is used | 1000 | `gqlguard.MaxFields` |
| What the resolvers count as visited | 30000 | `gqlguard.MaxVisits` |
| Operations and fragments | 16 | `gqlguard.MaxDefinitions` |
| The bytes of a name | 255 | `gqlguard.maxName` |

## Files

| What | At most | Constant | Past it |
|---|---|---|---|
| A file of tokens, or of a login | 64 KiB | `secret.MaxFile` | Refused |
| Tokens in a file | 64 | `secret.MaxTokens` | Refused |
| A file of certificates | 1 MiB | `tlscert.maxFile` | Refused |
| The key of a certificate | 1 MiB | `tlsfiles.maxKey` | Refused |
| The time to wait for another program that makes the same socket | 1 s | `unixsocket.lockWait` | An error |

A certificate, key or token that is refused while a server runs leaves the last good one in use.

## JSON and Redfish

| What | At most | Constant | Past it |
|---|---|---|---|
| Objects and arrays within one another in a document | 64 | `jsondoc.maxDepth` | An error, or `false` |
| The same in a resource | 64 | `redfish.maxDepth` | An error |
| Properties in a `$select` | 256 | `redfish.maxSelect` | The query is refused |
| Names in the path to one of them | 16 | `redfish.maxSegments` | The query is refused |
| Objects and arrays within one another in a PATCH | 8 | `redfish.maxPatchDepth` | The body is refused |
| Properties that a PATCH sets | 4096 | `redfish.maxProperties` | The body is refused |

## IPMI

| What | At most | Constant | Past it |
|---|---|---|---|
| A datagram | 65507 | `rmcp.maxDatagram` | `ErrValue` for one to be written |
| The bytes of a user's name | 16 | `rmcp.maxName` | `ErrNameLength` |
| The bytes of a password | 20 | `rmcp.keySize` | `ErrKeyLength` |
| The bytes of a message over KCS, each way | 300 | `ipmi.maxKCS` | An error |
| The bytes of a message over SSIF, each way | 255 | `ipmi.maxSSIF` | An error |

## QEMU and its devices

| What | At most | Constant | Past it |
|---|---|---|---|
| A line from QEMU's monitor | 2 MiB | `qmp.maxLine` | The client breaks |
| Events that wait for the handler | 1024 | `qmp.maxQueue` | The client breaks, as a lost event would go unnoticed |
| The time for the greeting | 1 min | `qmp.greetTime` | `New` fails |
| The time for the answer to a command | 10 s | `qmp.answerTime` | The client breaks |
| Answers that wait for the firmware on the eSPI bus | 8 | `espi.maxAnswers` | A further request gets no answer |
| The time that the firmware has for the warning of a reset | 1 s | `espi.stepBound` | The reset begins without it |
| The time that the emulator has to confirm a reset | 1 s | `espi.stepBound` | The host goes on without it |
| The time that `Settle` waits | 2 s | `espi.settleBound` | It returns `false` |
| Data in one access of a PCI function | 64 KiB | `vfiouser.MaxTransfer` | The access is refused. A longer message ends the connection |
| Descriptors with one message | 8 | `vfiouser.maxFDs` | The connection ends |
| Pieces of the machine's memory | 1024 | `vfiouser.maxMaps` | The piece is refused |
| The time for a client to say its version | 2 s | `vfiouser.greetIn` | The connection ends |
| The time for a client to go when the program ends | 1 s | `vfiouser.leaveIn` | The connection ends |
| A saved function | 256 MiB | `vfiouser.MaxState` | It is not saved, or not loaded |
| Interrupts of a function | 2048 | `configspace.maxVectors` | `New` panics |
