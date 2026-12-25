# Contributing to hamstor

Thank you for your interest in hamstor. This file explains how to report bugs and security problems, how to set up a development environment, and how pull requests are handled. hamstor is a hobby project: reports and pull requests are handled on a best-effort basis.

## Reporting bugs

Open an issue on GitHub and include:

- the hamstor version (shown on the dashboard under "System", or `dpkg -s hamstor`);
- the Debian release (`/etc/debian_version`);
- the steps that lead to the problem, what you expected and what happened instead;
- the relevant log lines (`journalctl -u hamstor`, see [Service and logs](https://github.com/hamstor-nas/hamstor/blob/main/docs/INSTALL.md#service-and-logs)) and, if useful, screenshots.

Remove anything private from logs and screenshots before you post them: **no serial numbers, WWNs or by-id names of drives** (`wwn-…`, `ata-…`, `nvme-…` and similar), **no passwords, keys or tokens**, and no host names, IP addresses or user names that you do not want to publish.

## Reporting security problems

Do **not** open a public issue, pull request or discussion for a security problem. Report it privately as described in [SECURITY.md](https://github.com/hamstor-nas/hamstor/blob/main/SECURITY.md).

## Development environment

hamstor is built natively on Debian 13 (x86-64) with Go, Node.js and npm from Debian. Everything you need is described in the existing documents:

- [README, "Building"](https://github.com/hamstor-nas/hamstor/blob/main/README.md#building): the packages to install and the `make` targets (`make build`, `make test`, `make lint`, `make run`, `make deb`).
- [docs/INSTALL.md](https://github.com/hamstor-nas/hamstor/blob/main/docs/INSTALL.md): building and installing the Debian package.
- [CLAUDE.md](https://github.com/hamstor-nas/hamstor/blob/main/CLAUDE.md): the project's ground rules and conventions (file header, UI texts in German and English, how system commands are run, the rules for each module). They apply to every contribution, not only to AI assistants.
- [docs/REQUIREMENTS.md](https://github.com/hamstor-nas/hamstor/blob/main/docs/REQUIREMENTS.md): what hamstor is meant to do; a new feature is added there before it is built.

**Test in a virtual machine.** hamstor runs as root and changes pools, drives, users and shares. Try your changes in a disposable Debian 13 VM, with file-backed test pools or spare virtual disks only, never against real pools or the disks of your own machine. See [Manual test in a Debian VM](https://github.com/hamstor-nas/hamstor/blob/main/docs/ZFS.md#manual-test-in-a-debian-vm) in docs/ZFS.md. The automated tests (`make test`) never run real `zpool`, `zfs` or user commands.

## Pull requests

- Keep changes small and focused: one topic per pull request, in small commits with a short summary on the first line.
- Add or update tests for the change, and update the documentation in `docs/` and the README where behavior changes. Behavior changes get an entry in `CHANGELOG.md` under "Unreleased".
- Before you open the pull request, `make lint` (gofmt, go vet, svelte-check and the link check of the Markdown files) and `make test` (Go tests and the tests of the frontend logic) must pass.
- New features that are not in `docs/REQUIREMENTS.md` should be discussed in an issue first.
- Every commit carries a `Signed-off-by` line (see below).

## Developer Certificate of Origin (DCO)

hamstor uses the [Developer Certificate of Origin](https://developercertificate.org/) instead of a contributor license agreement. By adding a `Signed-off-by` line to a commit, you certify that you wrote the change or otherwise have the right to submit it under the project's license. Copyright stays with you.

- Sign off every commit with `git commit -s`. It adds a line like `Signed-off-by: Your Name <your@email>` with the name and e-mail address from your git configuration.
- Forgot it on the last commit? Add it with `git commit --amend -s`.
- All contributions are licensed under the project's license, `AGPL-3.0-only`.

## Development with AI assistance

hamstor is developed with substantial help from AI coding assistants (Claude by Anthropic). Every change is reviewed and tested by the human maintainer, who is responsible for the project. The license (`AGPL-3.0-only`) applies unchanged.
