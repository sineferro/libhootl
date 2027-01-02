# How it works, and why this way

This page is for who changes one of the harder packages. For each it says what is guaranteed, how, and what breaks when somebody
makes it simpler. The contract is in the comment of the package, and counts where the two differ.
[Design decisions](design-decisions.md) has the rules that all packages share.

## A clock that is advanced: clock

**Guarantee.** All timers that are due within an advance fire at their own instants and in order, also those that a timer's
function arms on the way.

**How.** `Advance` goes from one instant to the next at which a timer is due. It sets the clock to that instant and fires all that
are due then. After that it looks again, because their functions may have armed more.

**Trap.** `Scaled` waits on another clock, and rounding can leave its own time a nanosecond short of the instant for which it was
woken. It would then be woken over and over while the other clock stands still. So it waits a nanosecond at least, counted from
the time that it has read, and not from a new look at the clock.

**Trap.** `AfterFunc` never runs the function before it returns, also with a time of 0. The caller may hold a lock that the
function needs.

## HTTP as it was sent: net/wire

**Guarantee.** A header line that nobody changes is written with the bytes that were read.

**Trap.** `net/http` in its place is much shorter, works in most tests, and changes the case and the order of every header.

**Trap.** Two rules of HTTP decide where a message ends, and a mistake in either has the next message read from the middle of this
one. An answer to HEAD has no body, whatever its `Content-Length` says. A request with `Transfer-Encoding` is refused, and not
half understood.

## A server that cannot be blocked: net/httpserver

**Guarantee.** Clients that hang keep their places for a limited time. `Serve` returns once each connection's goroutine has ended.

**How.** The number of connections is limited, and each state of a connection has its own limit of time: the head, the request,
the time between two, and a write of which the client reads nothing. Calls that wait for something ask `MayWait` first, and may
have half of the places at most.

**Trap.** The `WriteTimeout` of `net/http` looks like the limit for a client that does not read. It limits the whole answer, so it
ends every long answer to an honest client. `conn.Write` counts from the last byte that the client took.

**Trap.** Linux wakes a blocked write only when a third of the send buffer is free, which can be more than a megabyte. A slow
client does not read that much in a minute. So `conn.Write` tries again each second.

**Trap.** `Shutdown` waits for a connection that has sent nothing yet, as if it had a call. `hangUp` closes those first.

## A socket in place of an old one: net/unixsocket

**Guarantee.** A socket that a killed program left is replaced. One that is in use is never removed.

**How.** A lock on a file beside the socket is held while a new one is made. The package connects to the old one, to see whether
anybody has it open. Only then is the old file removed and the new socket bound.

**Trap.** Nobody else may connect, not even between the bind and a `chmod`. Linux gives the file the mode that the socket has at
the bind, so the mode is set first. Other systems do not. There the socket is bound in a directory that nobody else can enter, and
then linked to its place. That is why a path may be a little shorter there. A change of the umask would do on all of them, and
would hold for every other file that the process makes at that moment.

**Trap.** Without the lock two programs find the same abandoned socket, and the second removes what the first has just made. A
new socket also looks abandoned for an instant, between its bind and its listen.

**Trap.** The lock cannot be the socket itself, which cannot be opened as a file, and not the directory, which another program may
have locked for as long as it runs: see `files/dirlock`.

**Trap.** Go removes a socket's file when its listener closes, whatever is at the path by then. That is turned off, and the file
is removed only if it is still the same.

## A program and all that it started: process/group

**Guarantee.** The package never kills a process that is not its own.

**How.** The program gets a process group. When the program ends, the group is killed first, and only then does the package wait
for the program. Until somebody waits, the system does not give its number to another process.

**Trap.** `cmd.Wait` and then a kill of the group is the obvious order, and wrong. After the wait the number may belong to
somebody else.

**Trap.** With `Killed`, Linux ends the program when its parent ends, and by parent it means the thread. Go ends threads as it
likes. So the goroutine that starts the program keeps its thread until the program is gone.

**Trap.** With `Killed`, the kernel ends only the program itself. If that is a shell script which did not `exec`, the script's
children live on when the calling process is killed.

**How, with `Reaped`.** A reaper leads the group: the calling program's own binary, started again beside the program. It reads
from a pipe whose other end only the calling process has. The pipe ends with that process, and the reaper then kills its own
group. The program is still a child of the calling process, so its status and the reason of a failed start need no detour.

**Trap.** The reaper is in the group that it kills. As long as it is there, the number of the group is nobody else's. A reaper
outside of it would have to name the group by a number, which may be another's after the calling process is gone.

**Trap.** The reaper starts first. If the program did, a calling process killed between the two would leave it running.

**Trap.** A program that does not call `Reaper` would start itself as itself, again and again. So `Start` refuses if `Reaper` was
not called, and does not start the program before the reaper has said that it is one.

## A PCI function for a virtual machine: pcie/vfiouser

**Guarantee.** When `Serve` ends, the machine sees an end of file at the socket, and no reset of the connection.

**How.** The message in work is done and answered. `leave` then closes the sending half, and reads on without doing any of it,
until the client goes or a second is over.

**Trap.** The kernel resets a connection that is closed while something is unread, and a driver at work always has something on
its way. QEMU aborts on the reset, and the whole machine is gone.

**Trap.** `MaxTransfer` cannot simply be made larger. QEMU fails to send a message that does not fit into the buffer of its
socket.

**Guarantee.** A saved state that is damaged, or of another version, is refused before the device has changed.

**How.** A state begins with a checksum, and then has the version of the function's own part and that of the device's. The
checksum is looked at first, then the versions, and only then does the device get its bytes. An old state is so refused for its
version, and not for whatever its bytes happen to mean now.

**Trap.** `partVersion` changes with the place or the meaning of a register in the configuration space too, and not only with the
type `part`.

**Trap.** `OnMaster` is called with the locks of whoever called a method of the `Function`. A device that takes its own lock in it
waits for itself.

## The configuration space: pcie/configspace

**Guarantee.** A write changes the bits that a real function lets a machine write, and no others.

**How.** Beside the bytes there are two masks of the same size. One has the bits that a write sets, and the other those that are
cleared by writing a 1. A capability fills in all three when it is laid out, and `Write` knows no register by name but for the
few that do something.

**Trap.** The capability for virtual functions is the last one. A machine emulator adds capabilities of its own behind the last.

## A QEMU that ends with its caller: qemu/child

**Guarantee.** When the calling process is gone, whatever ended it, the QEMU goes too. What a QEMU wrote to its console before it
ended is read, if it is read within `lastWords`.

**How.** `process/group` runs the QEMU: as `Killed` on Linux, and as `Reaped` on other systems. On Linux a calling process that is
killed therefore ends the QEMU, but not what the QEMU has started. `child.Sandbox` keeps it from starting anything, and
`Command.Reaped` has a reaper on Linux too.

**Trap.** The calling process keeps the QEMU's own end of the console, so that it can take back what the guest has not read. The
console has no end for who reads it while that is open. So it is closed as soon as the QEMU has ended, whatever ended it.

**Trap.** `Finish` closes the client of the monitor before it waits for it. A process that has left the QEMU's group may still
have the monitor open, and the client would then wait for an end that does not come.

## The chipset at the bus: qemu/devices/espi

**Guarantee.** After `Settle` has returned true, the wires show the server's state, and the emulator has confirmed the last reset
or has had `stepBound` to do so. No message is lost or handled twice when the connection breaks.

**How.** Only the goroutine of `Serve` talks to the emulator. `Set` writes down what is wanted, and `move` takes the wires there
one step at a time, in the order of a chipset. Each end numbers its messages. After a new connection both say up to which number
they have received, and `link` sends the rest again.

**Trap.** A chipset holds its reset for a millisecond. Firmware that is emulated may sleep through that. So a reset lasts
`resetHold`, and until the emulator has told that it saw it, but no longer than `stepBound`.

**Trap.** Firmware may never acknowledge the warning of a reset. The host goes on after `stepBound`, as a chipset does. It does
not wait longer to be on the safe side, as the server would then never go off.

**Trap.** A message that has gone out cannot be taken back. If its `Send` has given up, the next message still waits for the
emulator's word on it, and that word must not end the `Send` of the next. The emulator also says so of a message that it threw
away in a reset, which is no success.

**Trap.** A firmware that has restarted knows nothing of what was said before. So `forget` ends each `Send` that began before
that, also one whose message has not gone out. One that began before there was any emulator goes on. The message that is on its
way may still reach the new firmware, so the emulator's word on it decides, and not the restart.

**Trap.** `ErrReset` promises that the firmware does not have the message, so that the caller can send it again. Where that is not
known, the error is `ErrUnsure`: the emulator took the message and the firmware restarted, both while nobody was connected, or
the two ends lost their counts. An emulator that ends the connection between its hello and its state may refuse the counts, or it
is chance. So this end takes a new identity, which loses the counts, only after the second time in a row.

## Parts on a bus: qemu/devices/i2c

**Guarantee.** A part never makes QEMU wait for anything but the part's own memory.

**How.** QEMU asks for each byte, and stops until it has the answer. `Serve` calls the `Device` directly, and `Set` changes what
the part holds from another goroutine.

**Trap.** The packet error code of PMBus covers the address of the part too. A part that is served at another address than it was
made with answers with codes that are wrong, and drivers then drop its readings.

## Parts on an SPI bus: qemu/devices/spi

**Guarantee.** A part never makes QEMU wait, as on an I2C bus. What it sends with a byte never depends on that byte.

**How.** `Exchange` takes what it returns from the phase that the bytes before have led to, and only then looks at the new one.

**Trap.** A read that goes from register to register shows them all as they were when it began, so that a number in two registers
is never half old. If the address stays, each byte is the register's current value instead. Firmware that waits for a bit reads
the same register within one transaction, and would wait for ever for a bit of the past.

**Trap.** The program's function is called without the lock, as it may change the part. So the write is in the register first, and
what the function changes stays.

**Trap.** A connection that is lost within a transaction ends without a last request. So `Select` forgets what was there before.

## Firmware by PLDM: qemu/devices/pldm

**Guarantee.** Whatever is written to the device, QEMU gets its answer at once. A request that comes again changes nothing twice.

**How.** The methods of the bus only collect a frame and put it into a queue. `Run` takes it from there, and it alone writes to
the bus. An answer to a request that changed something is kept, and given again if the same request comes under the same number.

**Trap.** To answer in `Stop` would be simpler. The answer is a write to the controller, and takes as long as the controller
likes. Meanwhile the device would not answer its next message, and QEMU stops the machine until a part has answered.

**Trap.** The answers that are kept go when the state changes. Otherwise a controller that cancels an update, and begins another
under the same number, would be given the old answer and no update.

**Trap.** An answer goes out before what the command makes the device ask. Until the controller has the answer to its
`UpdateComponent`, it does not know that it is to give data.

## Secrets in any writing: redact/credential

**Guarantee.** A secret is found also when each of its characters was escaped in its own way, as encoders disagree about which
characters they leave alone.

**How.** A secret is a chain of characters, and each character a small graph of all the ways to write it: `"`, `&quot;`, `%22`,
`\u0022` and so on. The search goes through a text once and follows all ways at the same time. So the work for a byte is limited,
whatever the text is.

**Trap.** A list of all the ways to write a whole secret is shorter to program. It grows with every character by a factor, and has
to leave out the mixed ones.

**Trap.** The graph of a character is made once and shared by all places where the character stands. When each place had its own,
a byte of a secret took up to 3 KiB of memory, and a secret can be a file of many KiB. `TestLongSecretsShareForms` holds that.

**Trap.** Hundreds of secrets must not mean hundreds of tries at each byte of a text. The first bytes at a place choose which
secrets are tried there: three, or six where an escape begins, since many secrets can begin with the same `&amp;`.

## Other values in place of known ones: redact/replace

**Guarantee.** One value becomes one other everywhere, in the notation and the escapes that it stood in, and what was written is
never taken for a value again.

**How.** A text is read as it is, and again with each layer of its escapes undone. Every reading keeps where in the one before
each of its bytes comes from, so a match in the last is a place in the text. A number is looked up by its digits, wherever as
many stand together as a number has.

**Trap.** Writing all spellings of a number into the set of texts is simpler. A MAC address has some ten, and as many for each
of the GUIDs that may be made from it, and 100,000 of them then take gigabytes. `TestManyNumbers` holds that.

**Trap.** Lines of base64 are one run only where an encoder made them so. Two tokens on two lines as long, or a word below a
token, read as one run too, and what comes of them is wrong. So only the widths that encoders use count.

**Trap.** A `+` is a blank in the query of a URL, and itself elsewhere. A text may have many URLs, so a query ends with the word
that it is in. Else one question mark in a log would turn each `+` behind it into a blank, and hide the values that have one.

**Trap.** Bytes in base64 may have a line that reads as text by itself. Replacing in that line alone shifts the rest.

**Trap.** A password such as `admin` cannot be hidden wherever it stands: each line of the log about an administrator then says
what the password is. `Ordinary` has the words for which this holds. The list has to be short: a word that is on it is left in
texts.

**Trap.** `hwid.Digits.FromMAC` does not count `ffff`, as a number may have it by chance. Here the MAC address is known, so a
number that is it with `ffff` between is one that was made from it.

**Trap.** To change the values again later, searching for the ones that stand there is simpler than `Refill`. A short one then is
found also where it stood before anything was replaced, and two that became alike cannot be told apart.

## The logins of URLs in a text: redact/texturl

**Guarantee.** Of a login that is written as people write it, no letter or digit is left beside the parts that a caller hides. The
package's comment has the logins that look like something common, for which this does not hold. `FuzzLogin` holds the rest.

**How.** What stands before the host is read before all else. If it has a colon and no port, the login goes on to the last `@`, up
to where the URL ends for certain: at a tag, at the next URL, or at a quote with a sign behind it that may follow a URL. Too much
may be taken for the login, such as a host, and never too little. Where a host may as well stand there, the table at the top of
`login.go` says which signs behind it make the text `Unclear`.

**Trap.** Ending a URL at the first quote, backslash or slash is right for a URL and wrong for its login. `smb://RV\rv:x@h` and
`smb://rv:a/b@h` lose no more than a name then, and the password stays without a word.

**Trap.** `Unclear` starts where the login does, and not behind the part of it that seems plain. In `https://rv:P@ss/word@h/a` the
host seems to be `ss`, and a caller that shows hosts would show a piece of the password.

**Trap.** A text whose login is redacted has to be read as one with a login. A single redaction before the `@` leaves no doubt, so
that `RedactHeader` changes nothing the second time. `<redacted:2>:<redacted:6>@` with an `@` in the path behind it is `Unclear`
again, as the user and the password may have been parts of a longer login.

**Trap.** A login that ends with its line may have been cut off or broken. The first word of the next line is hidden with it, also
without an `@`: a finding of the first half alone would say that all is well once it is waived.

**Trap.** Escapes are not undone before a text is read, as places are given in the text as it is. `sign` reads one sign at a
place, in whatever way it is written, and `coded` finds by it only the logins that the reader does not see.

**Trap.** A word can be a document of many KiB with thousands of URLs. A search from each of them to the word's end takes minutes.
`ahead` keeps what was found last, and `TestWorkGrowsWithText` counts the bytes that are read.

## IPMI over LAN: net/rmcp

**Guarantee.** A key is never printed, and a packet that was seen before is refused.

**How.** `Key` and `Cipher` keep their bytes behind a function. `fmt` prints the fields of a struct, exported or not, and does not
ask a `Format` method of a field that is not exported.

**Trap.** Real firmware breaks the rules in a few places, and a strict reader would not talk to it. Some add a whole block of
padding where none is needed, and some write another number of an enterprise into a pong. Each such exception has a comment
where it is made. Do not add one without.

## SNMP: net/snmp

**Guarantee.** A SET is done as a whole or not at all, and a walk ends.

**How.** The agent asks `View.Check` about all bindings before the commit, and also asks before it whether the answer can be
sent. A `Next` that does not go forward is answered with `genErr`.

**Trap.** A bulk answer is cut where it no longer fits. One that is cut before its first binding would have a walk ask for the
same again, without end and without a word, so it is `tooBig`.

**Trap.** A SET that is done and then answered with `tooBig` looks to the client like one that was not done. So the size is
looked at first.

**Guarantee.** A user of version 3 is served only at its own level, and no password or key is printed.

**Trap.** RFC 3414 leaves it to access control to refuse a level that is too low, and there is none here. So a message without
the proof or the privacy that its user has is refused as an unsupported level, as is one with more.

**Trap.** The size of an answer is asked for before it is written, once for each binding of a bulk answer. So it is counted,
not found by writing, and everything around the PDU, time and boots included, is set before the count.

**Trap.** The report of a time that is out of the window is signed, as a client takes no time from one that is not. A program
sends boots and time 0 at first and relies on it.

**Trap.** RFC 7860 and RFC 3826 have no vectors. The tests have requests that net-snmp sent instead.

**Trap.** Some programs write a number without the leading zero that keeps it positive, such as ff ff ff ff for a Gauge32. It
is read as meant.

## A question that is too large: api/gqlguard

**Guarantee.** No question takes long or gets a very large answer.

**How.** A question is looked at in three steps. Its text is measured before the library sees it. The depth and the fields are
counted by the library. While it is answered, the resolvers count what they visit, by `Budget`.

**Trap.** The library checks a question against the schema before its own limits hold, and does not stop when the client leaves.
So the first step is needed, although it looks like a second count of the same.

**Trap.** A name that the client gives a field is in the answer wherever that field is. So long names and many of them make each
visit count for more.

## Profiles beside an API: api/endpoint

Importing `net/http/pprof` registers its handlers on `http.DefaultServeMux`, with the command line, and without a token. So no
program here may serve that mux: `endpoint` has its own, serves the profiles behind the token only, and answers 404 for the
command line.

## Events for a Sentry: net/sentry

- Sentry's library adds to every event what it finds out: the name of the computer, the modules of the binary, the system and
  the device. `BeforeSend` therefore makes a new event from `Event` and takes two things of the library's: the random ID and its
  own name. Removing the integrations alone would leave the host name.
- The library reads `SENTRY_DSN`, `SENTRY_ENVIRONMENT` and `SENTRY_RELEASE` for what is left empty, and without a release it runs
  `git`. So all are set, and with no DSN no client is made.
- It takes `sent_at` from `time.Now`, in the local time, which has the zone of the computer. The watcher sets `time.Local` to UTC.
- Its transport for one request at a time has a method with a context, which its interface does not have. `bounded` calls it.
- Sentry wants the frames with the oldest call first, and a crash text has the newest first.
- The test of a whole request is what finds a new member after an update of the library. Do not loosen it to a search.
