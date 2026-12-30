# Security

## Reporting

Report a vulnerability privately, through GitHub's private vulnerability reporting: "Report a vulnerability" on the
repository's Security tab. Please do not open a public issue for one.

## Supported versions

Only the latest release is supported. A fix goes into the next release.

## Scope

These packages are for simulators and tests in labs and CI. The devices they simulate are not hardened against a hostile guest.

These are vulnerabilities:

- `redact/credential` leaves a secret that it was given in what it writes, in a form that its documentation names.
- `api/operator` answers a call without a token, or lets one that may only read change something.
- `files/secret` or `net/unixsocket` takes a file or a socket that others can read, against what its documentation says.
- A peer that malfunctions hangs a program or exhausts its memory: huge or endless answers, or nonsense.

`redact/credential/credentialtest` is for tests alone. It makes the keys of `redact/credential` cheap to guess, and stops a
program that is not a test.
