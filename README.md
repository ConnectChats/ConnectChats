# Search and summarize your chats in ChatGPT, Gemini, or Claude Code

[![CI](https://github.com/ConnectChats/ConnectChats/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/ConnectChats/ConnectChats/actions/workflows/ci.yml)
[![Attested builds](https://github.com/ConnectChats/ConnectChats/actions/workflows/attest.yml/badge.svg?branch=main)](https://github.com/ConnectChats/ConnectChats/attestations)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/ConnectChats/ConnectChats/badge)](https://scorecard.dev/viewer/?uri=github.com/ConnectChats/ConnectChats)
[![Go version](https://img.shields.io/github/go-mod/go-version/ConnectChats/ConnectChats?filename=go%2Fgo.mod&logo=go&logoColor=white)](go/go.mod)
[![TypeScript](https://img.shields.io/badge/TypeScript-WebCrypto-3178C6?logo=typescript&logoColor=white)](crypto.ts)
[![Encryption](https://img.shields.io/badge/encryption-X25519%20%C2%B7%20AES--256--GCM-2ea44f?logo=letsencrypt&logoColor=white)](#how-it-works)
[![License: FSL-1.1-ALv2 and AGPL-3.0](https://img.shields.io/badge/license-FSL--1.1--ALv2%20%7C%20AGPL--3.0-blue)](#license)

[![GitHub stars](https://img.shields.io/github/stars/ConnectChats/ConnectChats?logo=github)](https://github.com/ConnectChats/ConnectChats/stargazers)
[![Last commit](https://img.shields.io/github/last-commit/ConnectChats/ConnectChats)](https://github.com/ConnectChats/ConnectChats/commits/main)
[![Commit activity](https://img.shields.io/github/commit-activity/m/ConnectChats/ConnectChats)](https://github.com/ConnectChats/ConnectChats/pulse)
[![Website](https://img.shields.io/website?url=https%3A%2F%2Fconnectchats.com&label=connectchats.com)](https://connectchats.com)


ConnectChats is a plugin for your AI assistant. Link WhatsApp, Telegram, or Slack, choose which chats to share, and ask what you missed. Your assistant can find a decision buried in a group chat or draft a reply for you to approve.

[![Connect all your chats to your AI. ChatGPT is selected beside Claude and Gemini. Asked where Sophie said to meet, it answers “Café Lumen, by the window.”](docs/images/connectchats-cover.png)](https://connectchats.com/app/demo)

**[Try the sample WhatsApp account](https://connectchats.com/app/demo)** · [Set up your AI assistant](https://connectchats.com/setup.md) · [Watch the ChatGPT demo](https://connectchats.com/demo/connectchats-chatgpt.mp4)

## Host it yourself in one click

<p>
  <a href="https://render.com/deploy?repo=https://github.com/ConnectChats/ConnectChats"><img src="https://render.com/images/deploy-to-render-button.svg" alt="Deploy to Render" height="32"></a>
  <a href="https://www.heroku.com/deploy?template=https://github.com/ConnectChats/ConnectChats"><img src="https://www.herokucdn.com/deploy/button.svg" alt="Deploy to Heroku" height="32"></a>
  <a href="https://cloud.digitalocean.com/apps/new?repo=https://github.com/ConnectChats/ConnectChats/tree/main"><img src="https://www.deploytodo.com/do-btn-blue.svg" alt="Deploy to DigitalOcean" height="32"></a>
  <a href="https://codespaces.new/ConnectChats/ConnectChats?quickstart=1"><img src="https://github.com/codespaces/badge.svg" alt="Open in GitHub Codespaces" height="32"></a>
</p>

Each button deploys **ConnectChats self-hosted** from [`selfhost/`](selfhost/) with a Postgres database. Open its dashboard, create your passkey, and link your chat apps: **WhatsApp** (QR code), **Telegram** (your own account), **Slack**, and through mautrix's bridges **Discord, Signal, Instagram, Messenger, X, Bluesky, Google Messages, LinkedIn and LINE**.

Messages are stored encrypted with the code in this repository, and your AI app (ChatGPT, Claude, Gemini, Cursor…) lists, reads and searches them over MCP. [`selfhost/README.md`](selfhost/README.md) has the details, and `docker compose up` runs it on your own machine.

The hosted service at [connectchats.com](https://connectchats.com) adds more apps, chat-by-chat sharing, drafts, and passkey protection of the data key.

## The public encryption core

The code that encrypts stored messages in [ConnectChats](https://connectchats.com), published so that anyone can read how it works.

ConnectChats promises this:

> Stored messages are encrypted with a key that only your passkey can unlock. We keep no copy of that key, so we cannot read your stored messages.

The promise is for accounts protected by a passkey. An account can also be used without one; the service then keeps its key, as [Opening](#opening) describes.

This repository is the server code behind that sentence, and a self-hosted version of the service built on it (`selfhost/`, see above). The rest of the service (the dashboard, the tools for AI apps, accounts, infrastructure) is in a private repository, which includes this one as a git submodule at a fixed commit and calls it. The code here is the code the service runs, not a copy written for show.

The promise is about text at rest. It is not end-to-end encryption, and the section [When text is readable](#when-text-is-readable) lists where the server does see text.

## How it works

Every user has a **data key**: an X25519 private key. The server stores the public half. The private half is created in the browser and stored on the server only wrapped with a key that comes from the user's passkey (WebAuthn PRF), which never leaves the user's device. Accounts without a passkey are the exception (see [Opening](#opening)). The browser code that does this is part of the dashboard and is not in this repository.

Two services use the code here:

- The **backend** (Go, `go/`) receives messages from the chat apps and stores them. It only ever has the public half of a data key, so it can seal text and cannot open it.
- The **Worker** (Cloudflare Workers, TypeScript) answers the dashboard and the AI apps. It opens text with the data key of the user who is signed in.

### Sealing

`go/seal` seals, and `crypto.ts` holds the same format in TypeScript, with WebCrypto and no other dependency. The Go tests seal in Go and open with `crypto.ts`, and the other way round, so the two cannot drift apart unnoticed.

1. For each user the backend starts an **epoch**: a new X25519 key pair, used once. The shared secret of its private half and the user's public key, through HKDF-SHA256, gives an AES-256-GCM key (`seal.NewEpoch`).
2. The backend keeps that AES key in memory and stores the epoch's public half. The epoch's private half is dropped. A new epoch starts regularly (every hour in our service) and whenever a process starts (`go/epochs`).
3. Each text is sealed with the epoch's key and a random 12-byte nonce (`Key.Seal`). The additional data names the row the text belongs to (`MessageAAD`, `DraftAAD`, `AttachmentAAD`, `TranscriptAAD`), so a ciphertext copied to another row does not open.
4. Only the data key can derive an epoch's AES key again (`openEpoch` in `crypto.ts`).

What is sealed this way:

| What | Where |
|---|---|
| Message text, and the new text of an edit | `go/seal` `Key.Seal` with `MessageAAD` |
| Drafts an AI app writes | `DraftAAD` |
| Names of files | `AttachmentAAD` |
| Files a user chose to keep | `go/seal` `SealFile`: each file gets a key of its own, and that key is sealed for the user |
| Transcripts of voice messages | `TranscriptAAD` |
| Details of the activity log | `worker/activity.ts`, with a key derived from the data key |

Files are sealed in pieces of 1 MiB, each bound to its position, so a file can be opened as a stream and cannot be reordered or cut short without failing (`SealBytes`, `openBytesStream`).

The statements that call these functions (which row gets which sealed text) are in the private repository; what they must produce is fixed by the additional data above, which the Worker checks when it opens.

### Plain text on the way in

The chat apps are reached through open-source bridges, linked into the backend. A message is in plain text in the backend's memory from the moment the chat app delivers it until it is sealed, and is written to the database only sealed. No Matrix homeserver runs any more, so there is no stored copy of the event to remove.

Some bridges keep message text in tables of their own: the history a phone hands over when an account is linked, and buffers of messages whose handling failed. `go/prune` names those tables and how long their rows may stay; the backend deletes them once a history import is over.

### Opening

`worker/opener.ts` opens texts with the data key. The data key reaches the Worker in two ways:

- **The dashboard.** At sign-in the browser unwraps the data key with the passkey and sends it to the Worker over TLS. The Worker does not store it. It returns it to the browser inside the session cookie, sealed with AES-256-GCM under a key derived from a server secret (`worker/session.ts`). Each later request brings the cookie back.
- **AI apps.** When a user connects an AI app, the server keeps a copy of the data key for that app, encrypted so that only the app's access token unlocks it. This part is done by Cloudflare's OAuth library and is not in this repository.
- **Accounts without a passkey.** A user whose browser cannot make a passkey, or who chooses not to, can let the service keep their data key. It is created on the server and stored wrapped with AES-256-GCM under a key derived from a server secret, bound to the account id (`worker/server-key.ts`). Proving the account's email address opens it. Such a user can later protect the account with a passkey: a new data key is then made in the browser, and the stored copy and everything sealed for the old key are deleted.

## When text is readable

The promise covers stored text. These are its limits on the servers this code runs on. The dashboard in the browser is outside this repository; the privacy policy says what it collects.

1. **While a message arrives or is sent.** The bridge is the chat app's client, so the message is in plain text in the backend's memory until it is sealed. The history a phone hands over at linking stays in the bridge's own tables until the import is over. A file to keep, or a voice message to transcribe, waits unsealed in our storage until that is done.
2. **While it is used.** The Worker opens text to show it in the dashboard or to give it to an AI app. What a tool returns goes to that AI app's provider. A voice message that a user has transcribed is sent to a speech-to-text provider.
3. **While a session lasts, the server can open that user's data key.** Whoever holds the server's session secret and a user's session cookie, or an AI app's token, can derive the data key. Between sessions the server holds nothing that opens it. Two kinds of accounts are the exception, and for them the service keeps the key: the demo accounts we show to reviewers, and accounts whose users chose to have no passkey (`worker/server-key.ts`). Whoever holds the server secret and the database can open those accounts' stored text at any time.
4. **Not everything is sealed.** Chat names, contact names, profile pictures, message times, message kinds, and the size and type of files are stored as they are.
5. **A changed server is out of scope.** An operator who changes the running code can capture the keys of users who are active. The design protects stored data, for instance a copied database or a lost backup. It does not protect against the service itself turning hostile.

## Checking it

Run the tests:

```sh
npm ci
npm run typecheck
npm test
(cd go && go test ./...)
```

Compare what runs in production with this repository. The service reports the commit of this repository each of its two parts was built from, and a digest of the files it runs: `worker` is the TypeScript, `gateway` the Go backend.

```sh
curl https://api.connectchats.com/.well-known/connectchats-core
git checkout <commit>
npm run digest                      # the Worker's digest
(cd go && go run ./cmd/digest)      # the backend's digest
```

Check that a commit's code was built here by GitHub Actions from this repository. Each commit on `main` is archived and attested ([artifact attestations](https://docs.github.com/en/actions/security-for-github-actions/using-artifact-attestations)):

```sh
git archive --format=tar --prefix=connectchats-core/ -o connectchats-core.tar <commit> crypto.ts worker go
gh attestation verify connectchats-core.tar --repo ConnectChats/ConnectChats
```

What this does not prove: the reported commit and digest are the service's own word. Nothing here lets an outsider verify which code a server runs, and the private code around this repository is not public. Read this repository as a precise, checkable description of the design, and as a commitment that can be compared with what the service reports.

## Layout

```
crypto.ts              keys, epochs, sealing and opening of text and files, in TypeScript
worker/opener.ts       opens text with the data key
worker/session.ts      the session cookie that carries the sealed data key
worker/server-key.ts   the stored data key of accounts without a passkey
worker/activity.ts     sealing of the activity log
worker/files.ts        keys of kept files, and download links
test/                  tests of the above
go/seal/               sealing of text and files, in Go: what the backend runs
go/epochs/             the epoch each user's new text is sealed with
go/prune/              which bridge tables hold message text, and for how long
go/digest.go           the digest the backend reports
go/cmd/digest/         prints that digest for a checkout
scripts/digest.mjs     prints the Worker's digest for a checkout
selfhost/              the self-hosted ConnectChats the deploy buttons run (AGPL-3.0): dashboard, MCP, chat apps
selfhost/bridgekit/    runs a mautrix connector for it, sealing what arrives
selfhost/bridges/      one small program per bridged chat app
Dockerfile             builds selfhost/ and its bridges; render.yaml, app.json, .do/ and docker-compose.yml deploy the image
```

The database is passed in by the service. Nothing here reads configuration or knows an address.

## Security reports

Please report a weakness privately, through "Report a vulnerability" on this repository's Security tab.

## License

- **The encryption core** (`crypto.ts`, `worker/`, `go/` and the rest of the repository outside `selfhost/`): [Functional Source License 1.1, Apache 2.0 future license](LICENSE.md) (FSL-1.1-ALv2), copyright Qualtir. You may use, change and self-host it for any purpose except offering it to others as a commercial product or service that competes with ConnectChats. Two years after each version is published, that version is also available under the Apache License 2.0. `go/` is in addition available under the GNU AGPL-3.0, so that the self-hosted version can link it.
- **The self-hosted version** (`selfhost/`): [GNU AGPL-3.0](selfhost/LICENSE). Its bridges link mautrix's connectors, which are AGPL-3.0, so the whole program is: you may run, change and share it, and whoever offers a changed version to others over a network must offer them its source.
