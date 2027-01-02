# Bounds

The limits that the packages hold their input to, and what happens past them. [Design decisions](design-decisions.md#input) say
why there are any. A limit that the caller gives, as to `files/bounded` or `encoding/jsonwalk`, is not here.

A program can read only a constant with a capital letter, and none of `extern` and `mctp`, which are internal packages. The others
are found in the sources. A test compares this page with the constants, and fails if one whose name begins with `max` is missing.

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
| The bytes of an answer, unless `client.Config` says otherwise | 16 MiB | `client.usualAnswer` | `bounded.ErrTooLong` |
| The time for a call whose context has no deadline, unless `client.Call` says otherwise | 10 s | `client.usualLimit` | `client.ErrNoAnswer` |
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

## A program that has ended

The texts of the message of `api/ended` are cut to these. `process/crash` reads the text of a crash.

| What | At most | Constant |
|---|---|---|
| The bytes of a message's ID | 32 | `ended.MaxID` |
| The bytes of the program, its version and the reason, each | 64 | `ended.MaxName` |
| The error | 1 KiB | `ended.MaxError` |
| The stack | 32 KiB | `ended.MaxStack` |
| Frames of a stack | 64 | `crash.MaxFrames` |
| Panics that a program caught and tells of in a run, one of each kind and function | 16 | `caught.maxTold` |

`process/watch` reads what a program writes to its watcher. Lines past the first limit, and a line longer than the second, are
taken for a crash text. What is longer than that limit is read and not kept.

| What | At most | Constant |
|---|---|---|
| Lines that are taken as words of the program | 32 | `watch.maxWords` |
| The bytes of a crash text that are kept, and of one line | 64 KiB | `watch.maxCrash` |
| The bytes of a line that is written while the program runs. Its error is cut until it fits | 4000 | `watch.maxWord` |
| The descriptors that the watcher looks at for those that the program was handed | 65536 | `watch.maxDescriptor` |
| The file of certificates of `NAME_TELL_CA` | 32 KiB | `watch.maxCA` |
| A file of the kernel about the program's cgroup | 64 KiB | `watch.maxProc` |
| The time in which the program above is told, after the end. Process 1 of a container stays as long for the watcher | 5 s | `watch.patience` |

`net/sentry` sends one request for an event, and `process/watch` sends it within the time above. Of the answer the library reads
16 KiB.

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
| Names that the open objects of a document have, for `jsondoc.Faulty` | 65536 | `jsondoc.maxNamesHeld` | It returns `true` |
| The bytes of a pointer to a value, for `jsondoc.VisitScalars` | 1024 | `jsondoc.maxPointer` | `ErrBound` |
| The same for `jsondoc.ReadTree` | 2048 | `jsondoc.maxComparedPointer` | `ErrShape` |
| The bytes of a pointer to a link in a resource | 1024 | `redfish.maxPointer` | An error |
| The bytes of the path of the sessions | 1024 | `redfish.maxSessions` | It counts as not named |
| Properties in a `$select` | 256 | `redfish.maxSelect` | The query is refused |
| Names in the path to one of them | 16 | `redfish.maxSegments` | The query is refused |
| Objects and arrays within one another in a PATCH | 8 | `redfish.maxPatchDepth` | The body is refused |
| Properties that a PATCH sets | 4096 | `redfish.maxProperties` | The body is refused |

## A Redfish service

`redfish/service` answers what is over a limit with a message of the Base registry.

| What | At most | Constant | Past it |
|---|---|---|---|
| The body of a request | 64 KiB | `service.MaxBody` | 413 `PayloadTooLarge` |
| Sessions at a time | 32 | `service.MaxSessions` | 503 `SessionLimitExceeded` |
| The time that a session lasts without being used | 30 min | `service.SessionTimeout` | It ends |
| `$levels` of an `$expand` | 6 | `service.MaxExpandLevels` | 400 `QueryParameterOutOfRange` |
| References that one `$expand` replaces | 1024 | `service.MaxExpandBodies` | 507 `InsufficientStorage` |
| The bytes of the answer to an `$expand` | 4 MiB | `service.MaxExpandBytes` | 507 `InsufficientStorage` |
| Resources that `$metadata` looks at for their types | 2048 | `service.maxWalk` | Further types are left out |

## Secrets in a text

| What | At most | Constant | Past it |
|---|---|---|---|
| Secrets that overlap, which are replaced as one | 64 KiB | `credential.maxSpan` | They are replaced as several |
| Bytes from the end of a word, or from a quote that may end a URL, to the `@` of a login | 128 | `texturl.maxAway` | It is not looked for |
| URLs in a header that each stand in the query of the one before | 3 | `credential.maxWithin` | A login in a deeper one stays |
| Objects and arrays within one another | 10000 | `credential.maxNest` | What is deeper is read as text, and not as JSON |
| Bytes of all values to replace | 256 MiB | `replace.maxValues` | `ErrTooMuch` |
| Bytes of the secrets among them that are looked for | 1 MiB | `replace.maxSecrets` | `ErrTooMuch` |
| Bytes of a text whose values are replaced | 1024 MiB | `replace.maxText` | It is hidden whole |
| Base64 within base64 | 2 | `replace.maxPacked` | One that is a level deeper is hidden, with what is around it. Deeper still it is left, and not told of |
| Times that a text is read again after a replacement | 3 | `replace.maxPasses` | A value that a replacement set free is left, and told of |

## IPMI

| What | At most | Constant | Past it |
|---|---|---|---|
| A datagram | 65507 | `rmcp.maxDatagram` | `ErrValue` for one to be written |
| The bytes of a user's name | 16 | `rmcp.maxName` | `ErrNameLength` |
| The bytes of a password | 20 | `rmcp.keySize` | `ErrKeyLength` |
| The bytes of a message over KCS, each way | 300 | `inband.maxKCS` | An error |
| The bytes of a message over BT, without its length and number | 254 | `inband.maxBT` | An error |
| The bytes of a message over SSIF, each way | 255 | `inband.maxSSIF` | An error |
| The bytes of a message of a server to the program that is its controller | 300 | `extern.MaxMessage` | It gets no answer |

## SNMP

| What | At most | Constant | Past it |
|---|---|---|---|
| A request | 8192 | `snmp.maxDatagram` | It gets no answer |
| An answer, unless `Config.MaxAnswer` says otherwise | 1472 | `snmp.defaultMaxAnswer` | A bulk answer is cut; one without a binding, and any other, is `tooBig` |
| The least that `Config.MaxAnswer` may be | 484 | `snmp.minAnswer` | `New` refuses it |
| The most that `Config.MaxAnswer` may be | 65507 | `snmp.mostAnswer` | `New` refuses it |
| The bytes of a text in a SET | 1024 | `snmp.maxSetText` | `wrongLength` |
| The parts of an OID | 128 | `snmp.maxParts` | `ErrValue` from `ParseOID`, and a message with one gets no answer |
| The bindings of a request | 128 | `snmp.maxBindings` | `tooBig` |
| The bytes of a length, after the one that says how many | 4 | `snmp.maxLengthBytes` | The message is refused |
| The bytes of the name of a user | 32 | `snmp.maxUserName` | `New` refuses it, and a message with one gets no answer |
| The bytes of an engine ID | 32 | `snmp.maxEngineID` | `New` refuses it, and a message with one gets no answer |
| The least bytes of a password | 8 | `snmp.minSecret` | `New` refuses it |

## InfiniBand's cable

| What | At most | Constant | Past it |
|---|---|---|---|
| The words of 4 bytes in a packet, as its header has 11 bits for them | 2047 | `iblink.maxWords` | `ErrPacket`. `MaxSize` is a buffer for the longest datagram |

## Listings of PCI functions

| What | At most | Constant | Past it |
|---|---|---|---|
| A listing | 64 MiB | `pci.maxBytes` | It is refused |
| A line of one | 64 KiB | `pci.maxLine` | The listing is refused |
| Functions of a computer | 16384 | `pci.maxFunctions` | The listings are refused |
| Root buses, to compare two computers | 1024 | `pci.maxRoots` | They are not compared |

## Archives of cpio

| What | At most | Constant | Past it |
|---|---|---|---|
| The bytes of a name with its zero byte | 4096 | `cpio.maxName` | `ErrArchive`, or `ErrEntry` for one to be written |

## Device trees

| What | At most | Constant | Past it |
|---|---|---|---|
| Nodes within one another | 64 | `fdt.maxDepth` | `ErrTree`, or `ErrName` for one to be added |
| Numbers of 32 bits in an address, or in a size | 4 | `fdt.maxCells` | It counts as not said |
| The bytes of a name | 255 | `fdt.maxName` | `ErrTree`, or `ErrName` for one to be written |

## PLDM over MCTP

What is over a limit is dropped or refused, and told to `Config.Log` once for each cause.

| What | At most | Constant | Past it |
|---|---|---|---|
| The bytes of a frame after the address | 258 | `mctp.MaxFrame` | The next byte is refused on the bus |
| The bytes of a message | 2048 | `mctp.MaxMessage` | The message is dropped |
| The packets of a message | 40 | `mctp.MaxPackets` | The message is dropped |
| Messages that are being put together | 2 | `mctp.assemblies` | The first packet of another is dropped |
| The time between two packets of a message | 1 s | `mctp.idle` | The message is dropped |
| Frames that wait for the device | 8 | `pldm.queued` | The first byte of the next is refused on the bus |
| Answers that are kept for a request that comes again | 8 | `pldm.kept` | The oldest is forgotten |
| An image | 64 MiB | `pldm.maxImage` | The component is refused |
| The bytes that the device asks for at once | 1024 | `pldm.maxChunk` | It asks for no more |
| The time that the device waits in an update for the controller | 120 s | `pldm.idleAfter` | The update ends |
| The time for an answer to the device | 2 s | `pldm.answerWithin` | It asks again, three times in all |

## QEMU and its devices

| What | At most | Constant | Past it |
|---|---|---|---|
| A QEMU's standard error, for a caller that takes this value | 8 KiB | `child.MaxStderr` | The rest is dropped |
| The time for the rest of a console after its QEMU has ended | 2 s | `child.lastWords` | `Finish` goes on without it |
| The time for output that a process outside the group still holds, if the caller sets none | 1 s | `group.outputDelay` | It is closed |
| A line from QEMU's monitor | 2 MiB | `qmp.maxLine` | The client breaks |
| Events that wait for the handler | 1024 | `qmp.maxQueue` | The client breaks, as a lost event would go unnoticed |
| Different names of events | 4096 | `qmp.maxNames` | The client breaks |
| The bytes of an event's name | 128 | `qmp.maxName` | The client breaks |
| The bytes of an event's data, and of an error | 4 KiB | `qmp.maxData` | The client breaks, or the error is told without its words |
| The time for the greeting | 1 min | `qmp.greetTime` | `New` fails |
| The time for the answer to a command | 10 s | `qmp.answerTime` | The client breaks |
| Answers that wait for the firmware on the eSPI bus | 8 | `espi.maxAnswers` | A further request gets no answer |
| The time that the firmware has for the warning of a reset | 1 s | `espi.stepBound` | The reset begins without it |
| The time that the emulator has to confirm a reset | 1 s | `espi.stepBound` | The host goes on without it |
| The time that `Settle` waits | 2 s | `espi.settleBound` | It returns `false` |
| The time that `Send` waits for the firmware to have a free buffer | 5 s | `espi.takeBound` | It returns `ErrSlow` |
| Data in one access of a PCI function | 64 KiB | `vfiouser.MaxTransfer` | The access is refused. A longer message ends the connection |
| Descriptors with one message | 8 | `vfiouser.maxFDs` | The connection ends |
| Pieces of the machine's memory | 1024 | `vfiouser.maxMaps` | The piece is refused |
| The time for a client to say its version | 2 s | `vfiouser.greetIn` | The connection ends |
| The time for a client to go when the program ends | 1 s | `vfiouser.leaveIn` | The connection ends |
| A saved function | 256 MiB | `vfiouser.MaxState` | It is not saved, or not loaded |
| Interrupts of a function | 2048 | `configspace.maxVectors` | `New` panics |

## Test timings

`timings report` ends with an error past the limits of all its input, and so does the reader of the jobs of a run. A line
that is too long is left out and told. `timings draw` refuses a file past its limit. `timings record` shows what the tests
hold back at once past the last limit.

| What | At most | Constant |
|---|---|---|
| A line of `go test -json` | 1 MiB | `timings.maxLine` |
| The input | 2048 MiB | `timings.maxBytes` |
| Files of the input | 10000 | `timings.maxFiles` |
| Runs of tests and packages | 1048576 | `timings.maxRuns` |
| The name of a package, test, job or step, in bytes, past which it is cut | 1000 | `timings.maxName` |
| The file of the jobs of a run | 16 MiB | `timings.maxJobs` |
| Calls of one stack of a CPU profile, past which its outermost are left out | 512 | `timings.maxFrames` |
| A file of timings or of a profile that is drawn | 256 MiB | `timings.maxFile` |
| Output that is held of tests that have not ended | 16 MiB | `timings.maxHeld` |
| Failed tests that are told to a Sentry one by one, before one event says how many more | 20 | `timings.MaxTold` |
