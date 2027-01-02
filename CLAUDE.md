# libhootl

Go packages for testing software that manages hardware, without the hardware. Module `github.com/sineferro/libhootl`, Go 1.27,
unix only. Windows is out of scope and settled: no code paths, shims, CI, install notes or review findings.

`README.md` has what each package is for, and `CONTRIBUTING.md` the rules. Before changing a package that is in
`docs/implementation-notes.md`, read its section: it has what breaks if the code is made simpler. Rules for this machine alone, if
any, are in `CLAUDE.local.md` (git-ignored).

- Nothing here imports another sineferro project, and nothing describes a machine: that is roost's.
- Tight code: no slop, no API without a caller, no knob nothing sets. Standard library first, then the usual library for the job.
- Comments are rare and say why. Doc comments state the contract of an exported item.
- Every behaviour has a test that fails when it breaks. Parsers, decoders and guards have fuzz targets seeded from their tables.
- A flaky test is a bug. Prove a fix with `-count=500` on that test alone.
- Judge a check by its exit code. `make check` is all of them but `make e2e`, which needs QEMU, ipmitool and net-snmp.
- Data of real units and sites never enters this repository.
- The repository is self-contained: no private documents, decision numbers, planning phases or PR numbers in code or commits.
- `tools/` is a nested module. `make` reaches it, `./...` does not: run Go there from that directory.
- Agents push or change a remote only when the user asks.
