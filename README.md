# ConnectChats core

The code that encrypts stored messages in [ConnectChats](https://connectchats.com), published so that anyone can read how it works.

ConnectChats promises this:

> Stored messages are encrypted with a key that only your passkey can unlock. We keep no copy of that key, so we cannot read your stored messages.

This repository is the server code behind that sentence. The rest of the service (the dashboard, the tools for AI apps, accounts, infrastructure) is in a private repository, which includes this one as a git submodule at a fixed commit and calls it. The code here is the code the service runs, not a copy written for show.

The promise is about text at rest. It is not end-to-end encryption, and the section [When text is readable](#when-text-is-readable) lists where the server does see text.

## How it works

Every user has a **data key**: an X25519 private key. The server stores the public half. The private half is created in the browser and stored on the server only wrapped with a key that comes from the user's passkey (WebAuthn PRF), which never leaves the user's device. The browser code that does this is part of the dashboard and is not in this repository.

Two services use the code here:

- The **gateway** (Node) receives messages from the chat apps and stores them. It only ever has the public half of a data key, so it can seal text and cannot open it.
- The **Worker** (Cloudflare Workers) answers the dashboard and the AI apps. It opens text with the data key of the user who is signed in.

### Sealing

`crypto.ts` holds all of it, with WebCrypto and no other dependency.

1. For each user the gateway starts an **epoch**: a new X25519 key pair, used once. The shared secret of its private half and the user's public key, through HKDF-SHA256, gives an AES-256-GCM key (`newEpoch`).
2. The gateway keeps that AES key in memory and stores the epoch's public half. The epoch's private half is dropped. A new epoch starts regularly (every hour in our service) and whenever the gateway starts (`gateway/epochs.ts`).
3. Each text is sealed with the epoch's key and a random 12-byte nonce (`seal`). The additional data names the row the text belongs to (`messageAad`, `draftAad`, `attachmentAad`, `transcriptAad`), so a ciphertext copied to another row does not open.
4. Only the data key can derive an epoch's AES key again (`openEpoch`).

What is sealed this way:

| What | Where |
|---|---|
| Message text, and the new text of an edit | `gateway/messages.ts` |
| Drafts an AI app writes | `gateway/seal.ts` `sealDraft` |
| Names of files | `gateway/seal.ts` `sealAttachmentName` |
| Files a user chose to keep | `gateway/seal.ts` `sealFile`: each file gets a key of its own, and that key is sealed for the user |
| Transcripts of voice messages | `gateway/seal.ts` `sealTranscript` |
| Details of the activity log | `worker/activity.ts`, with a key derived from the data key |

Files are sealed in pieces of 1 MiB, each bound to its position, so a file can be opened as a stream and cannot be reordered or cut short without failing (`sealBytes`, `openBytesStream`).

### Removing the plain text

The chat apps are reached through open-source bridges and a Matrix homeserver (Synapse), which both hold a message in plain text while it passes through. `gateway/pruner.ts` removes those copies once the gateway has stored the message sealed:

- it blanks the content of the event in Synapse's database,
- it deletes the message's media,
- it deletes the rows of the bridges' own tables that hold message text (`gateway/prune-tables.ts`), once a history import is over,
- it then vacuums the tables it changed and starts a new write-ahead log segment, so the text does not stay in dead rows or old log files.

A message sent through ConnectChats stays in Synapse until the bridge reports that it was delivered, and for 24 hours at most.

### Opening

`worker/opener.ts` opens texts with the data key. The data key reaches the Worker in two ways:

- **The dashboard.** At sign-in the browser unwraps the data key with the passkey and sends it to the Worker over TLS. The Worker does not store it. It returns it to the browser inside the session cookie, sealed with AES-256-GCM under a key derived from a server secret (`worker/session.ts`). Each later request brings the cookie back.
- **AI apps.** When a user connects an AI app, the server keeps a copy of the data key for that app, encrypted so that only the app's access token unlocks it. This part is done by Cloudflare's OAuth library and is not in this repository.

## The Go half

`go/` holds the same sealing in Go, for a backend that is to replace the Node gateway. In it the bridges write
sealed messages straight to the database and no Matrix homeserver runs, so a message is never stored in plain
text on its way in. As of this commit that backend is not in production: the service still runs the gateway
described above.

- `go/seal` seals text and files exactly as `crypto.ts` does. Its tests seal in Go and open with `crypto.ts`,
  and the other way round, so the two cannot drift apart unnoticed.
- `go/epochs` is `gateway/epochs.ts`.
- `go/prune` names the bridge tables that hold message text, as `gateway/prune-tables.ts` does. The bridge's own
  process deletes from them; that code is not in this repository.
- `go/digest.go` gives the digest a Go service reports, over every Go file here that a service runs.

The Worker stays in TypeScript and opens what either half sealed.

## When text is readable

The promise covers stored text. These are its limits on the servers this code runs on. The dashboard in the browser is outside this repository; the privacy policy says what it collects.

1. **While a message arrives or is sent.** The bridge is the chat app's client, so the message is in plain text in the bridge and in Synapse until the pruner has run. A file to keep, or a voice message to transcribe, waits unsealed in our storage until that is done.
2. **While it is used.** The Worker opens text to show it in the dashboard or to give it to an AI app. What a tool returns goes to that AI app's provider. A voice message that a user has transcribed is sent to a speech-to-text provider.
3. **While a session lasts, the server can open that user's data key.** Whoever holds the server's session secret and a user's session cookie, or an AI app's token, can derive the data key. Between sessions the server holds nothing that opens it. The demo accounts we show to reviewers are the exception: the service keeps their keys.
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

Compare what runs in production with this repository. The service reports the commit of this repository each of its two parts was built from, and a digest of the files it runs:

```sh
curl https://api.connectchats.com/.well-known/connectchats-core
git checkout <commit>
npm run digest
```

Check that a commit's code was built here by GitHub Actions from this repository. Each commit on `main` is archived and attested ([artifact attestations](https://docs.github.com/en/actions/security-for-github-actions/using-artifact-attestations)):

```sh
git archive --format=tar --prefix=connectchats-core/ -o connectchats-core.tar <commit> crypto.ts gateway worker go
gh attestation verify connectchats-core.tar --repo Qualtir/connectchats-core
```

A service built from the Go half reports the digest of `go/`, which `go run ./cmd/digest` prints in that directory of a checkout.

What this does not prove: the reported commit and digest are the service's own word. Nothing here lets an outsider verify which code a server runs, and the private code around this repository is not public. Read this repository as a precise, checkable description of the design, and as a commitment that can be compared with what the service reports.

## Layout

```
crypto.ts              keys, epochs, sealing and opening of text and files
gateway/epochs.ts      the epoch each user's new text is sealed with
gateway/messages.ts    seals a message and stores it
gateway/seal.ts        drafts, file names, files, transcripts
gateway/pruner.ts      removes the plain-text copies in Synapse and the bridges
gateway/prune-tables.ts  which bridge tables hold message text
gateway/version.ts     the digest a service reports
worker/opener.ts       opens text with the data key
worker/session.ts      the session cookie that carries the sealed data key
worker/activity.ts     sealing of the activity log
worker/files.ts        keys of kept files, and download links
test/                  tests of the above
go/seal/               sealing of text and files, in Go
go/epochs/             the epoch each user's new text is sealed with, in Go
go/prune/              which bridge tables hold message text, for the Go backend
go/digest.go           the digest a Go service reports
go/cmd/digest/         prints that digest for a checkout
```

The database and the logger are passed in by the service. Nothing here reads configuration, opens a connection or knows an address.

## Security reports

Please report a weakness privately, through "Report a vulnerability" on this repository's Security tab.

## License

Copyright Qualtir. All rights reserved. The code is published to be read and checked. No license to use, copy or change it is granted.
