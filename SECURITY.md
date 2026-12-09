# Security policy

This repository holds the code that encrypts stored messages in ConnectChats, and the self-hosted version built on it (`selfhost/`). A weakness here matters, and we want to hear about it.

## Reporting a vulnerability

Report it privately, through **Report a vulnerability** on this repository's [Security tab](https://github.com/ConnectChats/ConnectChats/security/advisories/new). Please do not open a public issue.

A useful report says:

- what is affected: a file and function, or a part of the self-hosted dashboard;
- how to reproduce it, or why it holds;
- what an attacker gains: reading stored text, signing in to a dashboard, moving a ciphertext to another row, and so on.

We confirm that we received the report, keep you informed while we work on it, and credit you in the advisory unless you ask us not to.

## Scope

- The encryption core: `crypto.ts`, `worker/`, `go/`. The design and its stated limits are in [README.md](README.md#when-text-is-readable); a way around those limits is in scope, the limits themselves are not.
- The self-hosted version: `selfhost/`, its deploy configurations and its dashboard.

The hosted service at connectchats.com runs code that is partly private. Report weaknesses in it the same way.

## Supported versions

Fixes go to `main`. Self-hosted instances get them by redeploying from `main` or from the latest release.
