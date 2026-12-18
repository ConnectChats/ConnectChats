# ConnectChats self-hosted

ConnectChats on your own server. Link **WhatsApp, Telegram, Slack, Discord, Signal, Instagram, Messenger, X, Bluesky, Google Messages, LinkedIn and LINE**; their messages are stored encrypted with the [encryption core](../README.md#how-it-works) in this repository, and your AI app (Claude, ChatGPT, Gemini, Cursor…) lists, reads and searches them over MCP.

One image and a Postgres database. The [deploy buttons](../README.md#host-it-yourself-in-one-click) start both.

## After deploying

Open the app's URL and create your passkey. The dashboard signs in with passkeys only: your fingerprint, face or device PIN.

To make sure the first passkey is yours, and not made by someone who found the address before you, creating it asks once for the `ACCESS_TOKEN` from your hosting dashboard (Render: Environment; Heroku: Settings → Config Vars; DigitalOcean: the value you entered; Railway: the service's Variables). Add a passkey on each device you use from the Passkeys section. If you lose them all, **Lost your passkey?** on the sign-in page makes a new one with the token.

Passkeys need the instance to be opened by its domain name over https, or on `localhost`; the hosting platforms above give you an https address.

### WhatsApp

Click **Link WhatsApp** and scan the code with your phone: WhatsApp → Settings → Linked devices → Link a device. The instance becomes a linked device, like WhatsApp Web. WhatsApp hands over recent history, then every new message.

### Telegram

Telegram lets third-party apps sign in only with an API ID of their own:

1. Sign in at [my.telegram.org](https://my.telegram.org/apps) → API development tools and create an app (any name and platform).
2. Set its `api_id` and `api_hash` as `TELEGRAM_API_ID` and `TELEGRAM_API_HASH`, and redeploy.
3. In the dashboard, enter your phone number, the login code Telegram sends to your Telegram app, and your cloud password if you set one.

Your private chats, groups and channels are stored. At every start the newest messages of your 50 most recent chats are fetched, which also fills in what arrived while the instance was down.

### Slack

1. In the dashboard, click **Create the ConnectChats Slack app**. Slack opens with the app's manifest filled in; pick your workspace and create it.
2. Click **Install to Workspace** and allow it.
3. Copy the **User OAuth Token** (`xoxp-…`) and paste it in the dashboard.

The channels, private channels, group messages and direct messages you are in are fetched every minute, with thread replies; the first run fetches the last week.

### Discord, Signal, Instagram, Messenger, X, Bluesky, Google Messages, LinkedIn, LINE

These run as bridges: [mautrix](https://github.com/mautrix)'s connectors (and [beeper/line](https://github.com/beeper/line) for LINE), unchanged, each in a small program of its own (`bridges/<app>`) around [`bridgekit`](bridgekit), which seals what they receive into the same tables as the apps above. A bridge starts the first time you click **Link**, and afterwards whenever the instance starts with an account linked to it, so apps you do not use take no memory.

Each app signs in the way its connector does, and the dashboard shows the steps:

| App | How you sign in |
|---|---|
| Discord | Scan a QR code with the Discord app, or email or phone and password |
| Signal | Scan a QR code: Signal → Settings → Linked devices |
| Google Messages | Scan a QR code: Messages → Device pairing, or sign in with Google |
| Instagram, Messenger | Username and password (Messenger Lite), or your browser's cookies |
| X, LinkedIn | Your browser's cookies, or password |
| Bluesky | Server, handle and app password |
| LINE | Email and password |

For a cookie sign-in, sign in to the site in your browser, copy the **Cookie** header of any request to it from the developer tools (Network tab), and paste it into the dashboard. The values stay on your instance.

The hosted service carries fixes of its own to some connectors; the self-hosted version runs them as upstream publishes them, so an app may misbehave here where it works there. Not included:

- **Google Voice**: upstream's connector cannot sign messages for personal accounts and loses its sign-in after 14 days.
- **KakaoTalk**: its connector needs a profile file made by hand from a device; the dashboard cannot make one.
- **TikTok**: its connector does not build against the current mautrix.

### Your AI app

The dashboard shows the MCP endpoint, `https://<your-app>/mcp`. It takes `ACCESS_TOKEN` as a bearer token:

```sh
claude mcp add --transport http connectchats https://<your-app>/mcp \
  --header "Authorization: Bearer <ACCESS_TOKEN>"
```

For apps that take only a URL, such as custom connectors in Claude or ChatGPT's developer mode, use `https://<your-app>/mcp/<ACCESS_TOKEN>` and keep that URL private.

Then ask: *"What did Sophie say about where to meet?"*

## Tools

| Tool | Does |
|---|---|
| `list_chats` | the chats, most recently active first, with message counts; filter by `whatsapp`, `telegram` or `slack` |
| `read_chat` | a chat's messages, newest first; page back with `before` |
| `search_messages` | messages that contain all the given words |

All three only read. Nothing is ever sent from your accounts.

## Configuration

| Variable | |
|---|---|
| `DATABASE_URL` | Postgres connection string. Required. |
| `ENCRYPTION_SECRET` | Wraps the data key and the stored Telegram session and Slack token. At least 16 characters. Required. **Don't change it on its own**: what is stored opens only with the secret it was stored under. To change it, set `PREVIOUS_ENCRYPTION_SECRET` too. |
| `PREVIOUS_ENCRYPTION_SECRET` | The `ENCRYPTION_SECRET` before a change. On the next start the instance moves what it wrapped to the new secret, and logs that this can be removed. |
| `ACCESS_TOKEN` | Authorizes AI apps at `/mcp`, and makes the dashboard's first passkey (or a new one when all are lost). At least 16 characters. Required. |
| `TELEGRAM_API_ID`, `TELEGRAM_API_HASH` | From [my.telegram.org](https://my.telegram.org/apps). Without them the Telegram card says how to get them. |
| `PUBLIC_URL` | The app's URL, for the addresses the dashboard shows. Render's `RENDER_EXTERNAL_URL` and DigitalOcean's `APP_URL` are read when it is not set; otherwise the request's host is used. |
| `PORT` | 8080 when not set. |
| `BRIDGES_DIR` | Where the `bridge-<app>` programs are. `/app/bridges` in the image. |
| `SEARCH_SCAN` | How many of the newest messages `search_messages` opens. 5000 when not set. |

## How the messages are kept

On first start the instance makes a data key (X25519) and stores it wrapped with a key derived from `ENCRYPTION_SECRET`, in the same format the service uses for accounts without a passkey ([`worker/server-key.ts`](../worker/server-key.ts)). Each message is sealed with [`go/seal`](../go/seal) under an epoch from [`go/epochs`](../go/epochs), bound to its chat and message id. Search opens the newest messages in memory, since the database holds no readable text. The Telegram session and the Slack token are sealed too.

This protects a copied database or a lost backup: without `ENCRYPTION_SECRET` the messages do not open. It does not protect against whoever runs the instance, who holds both. Chat titles, sender names and times are stored as they are, as in the service.

**Sessions are the exception**: the linked device's keys of WhatsApp (and of Messenger's encrypted chats), and the sessions and cookies of the bridged apps, are kept in their connectors' own tables (`whatsmeow_*` in `public`, the rest in a `bridge_<app>` schema per app), unsealed. Whoever has the database can act as those accounts until you sign them out. Protect the database like a password.

## Hosting notes

The chat apps stay connected only while the instance runs, so pick hosting that does not sleep. Each bridge in use takes 30–100 MB of memory; 512 MB is enough for the three built-in apps and a few bridges, 1 GB or more for many.

The deploy buttons start the image the release workflow publishes to `ghcr.io/connectchats/connectchats`, so a deploy does not compile anything.

- **Render**: the Blueprint uses the Starter web service and the Basic database (about $13 a month together). On the free tier the service sleeps when idle and the free database is deleted after 30 days.
- **Heroku**: Basic dyno and Essential Postgres.
- **DigitalOcean**: when you create the app, enter long random values (`openssl rand -hex 32`) for `ENCRYPTION_SECRET` and `ACCESS_TOKEN`. If App Platform doesn't ask for them, add them to the `web` component (the app's Settings → `web` → Environment Variables): the instance does not start without them. Set them there and not for the whole app, since the component's own values win.

  Earlier versions of the DigitalOcean template filled both with placeholder text, which is public. The instance refuses to start with those values. If yours ran with them, anyone who found its address could read its messages through the AI endpoint or sign in to the dashboard. To secure it:

  1. On the `web` component, set `ACCESS_TOKEN` and `ENCRYPTION_SECRET` to new random values, and `PREVIOUS_ENCRYPTION_SECRET` to the old placeholder, `replace-with-a-long-random-secret`. The stored messages move to the new secret.
  2. Sign in to the dashboard. Remove any passkey you don't recognize, and check that every linked chat account is yours.
  3. Set `ENCRYPTION_SECRET` to another new random value, and `PREVIOUS_ENCRYPTION_SECRET` to the one from step 1. This signs out everyone who is still signed in, which removing a passkey does not do.
  4. Sign in again and check the passkeys once more. Then give your AI app the new `ACCESS_TOKEN`.
- **Railway**: the [template](https://railway.com/deploy/connectchats) starts the published image with a Postgres database, generates `ENCRYPTION_SECRET` and `ACCESS_TOKEN`, and sets `PUBLIC_URL` to the Railway domain. Find `ACCESS_TOKEN` under the ConnectChats service's Variables. To build from source instead, create a project from this repository and add Postgres; [`railway.json`](../railway.json) sets the build. Set the variables above, with `DATABASE_URL` referencing the database.
- **Your machine**:

  ```sh
  export ENCRYPTION_SECRET=$(openssl rand -hex 32) ACCESS_TOKEN=$(openssl rand -hex 32)
  docker compose up --build
  ```

  Then open http://localhost:8080 (passkeys work on `localhost` without https). Nothing needs to reach the instance from outside, so it works behind NAT. `docker compose up --build` builds the image from this repository instead of pulling it; Signal's library makes that take a while.

Run one copy at a time: two instances linked to the same WhatsApp take the connection from each other.

## Development

```sh
cd selfhost
go test ./...                                   # unit tests
TEST_DATABASE_URL=postgres://... go test ./...  # and the database and end-to-end tests
(cd bridgekit && TEST_DATABASE_URL=postgres://... go test ./...)   # bridgev2 with a made-up chat network
(cd bridges/discord && go build -tags goolm .)  # a bridge; Signal also needs Signal's C library (see Dockerfile)
```

## License

[GNU AGPL-3.0](LICENSE). The bridges link mautrix's connectors (AGPL-3.0) and other connectors under MIT; the encryption core in `../go` is licensed under MIT. Linked libraries keep their own licenses: [mautrix-go](https://github.com/mautrix/go) and [whatsmeow](https://github.com/tulir/whatsmeow) (MPL-2.0), [gotd](https://github.com/gotd/td) (MIT), [LINE](https://github.com/beeper/line) (MIT). The dashboard embeds Google Sans Flex and JetBrains Mono under the SIL Open Font License (`assets/fonts/`); the apps' logos are their owners' marks, shown to name the apps.
