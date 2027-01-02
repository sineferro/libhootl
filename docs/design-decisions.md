# Design decisions

What the packages hold to, and why. [Implementation notes](implementation-notes.md) say how the harder ones do it, and
[bounds](bounds.md) has the limits.

## What is in the library

**What describes no machine and has more than one user is here.** Several programs need the same clock, the same refusal of a file
with a wrong key, the same server that a client which hangs cannot block. A copy in each of them drifts, and a mistake is then
mended in one. What describes hardware as data stays out, because it changes with the hardware and not with the programs.

**No package is here for later.** Each came out of a program that uses it. What only looks alike in two programs stays where it
is.

**Each package stands by itself.** The packages share habits, but no type that a program would have to adopt as a whole. Who
wants only the clock gets only the clock. A [test](architecture.md#who-may-import-whom) holds this, because imports creep in one
at a time.

**A format that two programs speak to each other is here, with its examples.** `net/iblink` is what a simulated card and its
switch say to each other. Each had its own reader, and a file of examples that had to be the same in both. The package knows
neither side: a card builds its packets in place, a switch reads the management in them, and both count bytes by one rule.

**The programs in `tools` are a module of their own.** They read file systems and compressed archives with large libraries. In one
module with the packages, every user of the packages would have to take the versions of those too. The two are in one repository,
so that a package and the program that needs it can change together. A program there imports nothing that is internal to the
library, because the library that it is built with may be an older or a newer one.

**The standard library first, then the usual library for the job.** That is Cobra for a command line, huma for an API that
describes itself, and go.yaml.in for YAML. A dependency is code that nobody here has to mend. Own code needs a reason:

| Package | Why it does not take the usual library |
|---|---|
| `net/wire` | `net/http` changes the case and the order of headers, and adds some. A copy of a device's answer must not |
| `clock` | A test and a simulation need timers that fire in order at their exact instants, and a scale that can change or be 0 |
| `encoding/jsonwalk`, `encoding/jsondoc` | A decoder into a struct has no limit for each value, and loses the bytes as they were |
| `files/yamlfile` | It uses the usual parser, and refuses what that parser accepts and a person did not mean |
| `redact/texturl` | `net/url` reads one URL that is written right, and refuses one with a sign in its password that has to be escaped |
| `firmware/fdt` | Other readers build a new tree when they write one. Within an image a tree has to keep its size and its order |
| `encoding/cpio` | The usual one loses the numbers of devices, and others take an archive that was cut for a whole one |
| `redact/credential` | Replacing a text finds a secret as it is, and not as JSON, HTML or base64 wrote it |

**It is for unix alone.** Process groups, unix sockets, file locks and passed file descriptors are used directly.
A few packages, `BROWSER` in the Makefile, also build for `js/wasm`, because simulators in a browser read the same files. What a
browser does not have fails there, or has nothing to do, and the package's `_js.go` file says which.

## Input

**Whoever sends the input may be broken, and is not an attacker.** A device under test may answer without end, with nonsense, or
not at all. A program has to get through that without hanging, without using up its memory, and without a crash. Input that
somebody makes up to defeat a check is out of scope, but where [SECURITY.md](../SECURITY.md) says otherwise.

**Every input has a limit, in bytes and in number.** A limit on the number alone is not enough: a few hundred large items use up
the memory too. Input over a limit is an error and is never cut, because a text that was cut looks like a damaged one.

**What a package here reads is read by that package everywhere.** A limit is worth as much as the path that goes around it. A
second reader, written quickly in a test or a new command, is the one that has no limit and that nobody fuzzes.

**An error about a peer's input names the rule, and never quotes the input.** Errors go into logs and bug reports, and the input
may have a password in it. Callers compare errors with `errors.Is`. There are two exceptions, for a reader who wrote the input
and looks for the mistake. `files/yamlfile` quotes the file, so it is not for files with secrets, for which there is
`files/secret`. `gqlguard.Mistakes` names what is wrong in a question, for the client that asked it.

**A mistake is refused, and not guessed around.** An unknown key in a file, a member that a call does not have, YAML that means
something else than it seems to say: each is told at once. A quiet default would show much later, as a wrong result.

## Time

**What waits as a part of a simulation, or for a peer, takes a `clock.Clock`.** A simulation can so run faster or stand still, and
a test never sleeps.

**An advance steps through every instant at which a timer is due.** To jump to the end was the other way. It fires late timers at
the wrong time, and the result then depends on whether somebody advanced an hour once or a minute sixty times.

**Limits that only protect the program are on the real clock, and take no other.** Those of `net/httpserver` are such. A simulated
clock may stand still for as long as somebody likes, and a socket that waits by it would never be closed.

## Servers

**What other computers can reach is refused unless the caller asks for it.** `net/listen` and `net/httpserver` accept plain text
only on this computer. A simulator that is open to a network by accident is easy to make and hard to notice.

**A `Serve` returns when everything that it started has ended.** No goroutine and no connection is left, but for a
connection that a handler of HTTP has taken over. A test can then check that nothing leaks, and a program can start again in the
same process. The caller ends it by a context or, where it serves one connection, by closing that.

**`Serve` closes what it was given**, so there is one rule for who closes a listener, whatever the way in which it ends.

**What is replaced on the disk is read again, and the last good one stays.** Tokens and certificates are renewed by other
programs. A simulator must not need a restart for that, as a restart is a power failure for what it simulates. If the new file is
broken, serving with the old one is better than not serving.

## An API for the operator

**It is apart from what is simulated.** What the operator API changes is what a program under test gets to see. If that program
could reach the API, it could change its own test.

**A token may do everything, or only read.** There are no users and no roles. Who needs more puts a proxy in front. A call is
closed to readers until its `Call.Readers` says otherwise, so a new call is not open by oversight.

**Every refusal has a fixed word**, but for that of a missing or wrong token, which is a 401 without a body. A client decides by
the word. The detail beside it is for a person, and its text may change.

**The document comes from the code.** `api/operator` makes the OpenAPI document from the calls that it serves, and `New` panics if
a call, its types and its example do not fit together. A mistake of that kind shows in the first test and not at a client.

**A client that fell behind is told so.** An `api/eventlog` keeps a limited number of events. It never lets a client believe that
it has seen all of them.

**A question in GraphQL is measured by what it visits.** The depth alone says little: a short question that goes round in a graph
visits every part of it many times. A question over a limit is refused as a whole, since half an answer looks like a smaller
machine.

**A client has one method for each call, and the library the rest.** `api/client` knows how to ask: where a token goes, how long
to wait, what is no answer. Which calls there are is said by the program's own package on it. A client made from the OpenAPI
document would have to be made anew for each release, and refuse what the release before did not know.

**What another program drives is told each thing once.** A parent cannot know whether its message was lost or only the answer. So
it sends the same again, and by the number in it `api/driven` gives the same answer without doing it twice.

**A driven time never goes back.** A parent that slows the time down is heard a little late, and by then the simulator is ahead.
To set it back would have events come before their causes, and to let it go on from there would add a little at each change, for
good. So it stands until the line has reached it. Only the first line sets the time as it likes, and what waits has as long left
as it had: a simulator begins with the time of the computer, which means nothing to a parent whose own time begins in another
year.

**A message with a wrong number is no sign of the parent.** It is from a parent of another run, and what the simulator was told
last is as old as before. Any other counts as it arrives and until it is answered: a parent whose message waits is there.

**A hold has an ID.** It ends by itself, since who took it may be gone. Without an ID a parent that was slow would take a snapshot
under a hold that is over, or under somebody else's, and believe that all its snapshots are of one instant.

**A doubt does not end by itself.** `api/validity` keeps each reason why a result may be worth nothing. It goes when an operator
accepts it, who has to name the event that raised it, or when the program replaces the state that it was about.

## Files that a program writes

**A file is whole or not there.** Programs are killed, and computers lose their power. A half-written state that loads is worse
than none.

**A saved state has a version, and another version is refused.** Most decoders ignore a field that they do not know and leave a
missing one at zero, so an old state would load with quiet mistakes. `files/sealed/sealedtest` makes a test fail when the type
has changed and the version has not.

**A digest is against damage, and not against forgery.** Whoever can write the file can write the digest.

## Emulated devices

**A device runs in a process of its own, beside QEMU.** It needs no change of the guest, no driver on the host and no
privileges, and it can be written in Go.

**The package keeps the protocol, and the device its behaviour.** `pcie/vfiouser` knows nothing of a product. The packages below
`qemu/devices` know some chips by their data sheets, and no machine. So the protocol is tested without a device, and the device
without QEMU.

**A part on a bus answers from what it holds.** QEMU stops the whole machine until a part on an I2C or SPI bus has answered. A
part that computed something, or asked another program, would stop the guest's time with it.

**What QEMU lacks is in [qemu-build](https://github.com/sineferro/qemu-build)**, a build of QEMU with patches. The devices
`espi-extern`, `i2c-extern` and `i2c-extern-controller` are in no release of QEMU, nor is `ssi-extern`. `pcie/vfiouser` and
`qemu/qmp` need only what QEMU has.

## Tests

**A test waits for an event, and never for time.** A sleep is too short on a busy computer and wasted on an idle one.

**What is written for others to test with is a package.** `clocktest`, `rmcptest`, `espitest` and their like are public, since who
builds on a package has to test that.

**The other side is somebody else's program.** `net/rmcp/e2e` talks to ipmitool, `net/snmp/e2e` to net-snmp, and `qemu/e2e` to a
QEMU. A client and a server from the same code agree on their common mistakes.

**What reads bytes from outside is fuzzed.** The seeds are the cases of the tables, and run in each `go test`.

## A release

**What judges a program is written once, and runs from `go.mod`.** `cmd/release` and `scripts/version.sh` were scripts that each
project had a copy of, and the copies came to differ. A project now names one version of this module for the library and for both,
and a person runs what CI runs.

**The licences are those of what is linked.** To print the licences of a list that people keep fails when the list is old. To
print all that lie in a module names data that the program does not have. So the tool asks Go what is linked, and looks at the
root of each module and beside those packages and their embedded files.

**A list still says which modules a program may link.** That is a decision, so a person writes it down. The list has to be exact:
a line that is not needed would let the module come back without anybody looking at it.

**The version is found by a shell script.** It is a few questions to git, and a program would only ask the same ones.
