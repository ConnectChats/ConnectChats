# ConnectChats MVP

A small ConnectChats you run yourself. A Telegram bot stores the messages of the chats you add it to, sealed with the [encryption core](../README.md#how-it-works) in this repository, and an MCP endpoint lets an AI app (Claude, ChatGPT, Gemini, Cursor…) list, read and search them.

One Go binary and a Postgres database. The [deploy buttons](../README.md#run-your-own-in-one-click) start both.

## After deploying

1. **Make a bot.** In Telegram, open [@BotFather](https://t.me/BotFather), send `/newbot`, and set the token as `TELEGRAM_BOT_TOKEN` (the Render and Heroku buttons ask for it; you can add it later).
2. **Claim the bot.** In a private chat with it, send `/start <ACCESS_TOKEN>`, with the `ACCESS_TOKEN` from your hosting dashboard, then delete that message. Until then the bot stores nothing.
3. **Add the bot to your chats.** Add it to the groups and channels your AI should read. It stores only those, and your private chat with it; it leaves any chat someone else adds it to. In groups a bot sees only commands until you make it an admin, or send `/setprivacy` to @BotFather and choose *Disable* before adding it.
4. **Connect your AI app.** Open the app's URL; the page shows the MCP endpoint, `https://<your-app>/mcp`. It takes `ACCESS_TOKEN` from your hosting dashboard as a bearer token:

   ```sh
   claude mcp add --transport http connectchats https://<your-app>/mcp \
     --header "Authorization: Bearer <ACCESS_TOKEN>"
   ```

   For apps that take only a URL, such as custom connectors in Claude or ChatGPT's developer mode, use `https://<your-app>/mcp/<ACCESS_TOKEN>` and keep that URL private.

Then ask: *"What did Sophie say about where to meet?"*

## Tools

| Tool | Does |
|---|---|
| `list_chats` | the chats, most recently active first, with message counts |
| `read_chat` | a chat's messages, newest first; page back with `before` |
| `search_messages` | messages that contain all the given words |

All three only read. The bot sends nothing except its answer to `/start`.

## Configuration

| Variable | |
|---|---|
| `DATABASE_URL` | Postgres connection string. Required. |
| `ENCRYPTION_SECRET` | Wraps the data key. At least 16 characters. Required. **Never change it**: the stored messages open only with the secret they were stored under. |
| `ACCESS_TOKEN` | What an AI app presents to `/mcp`. At least 16 characters. Required. |
| `TELEGRAM_BOT_TOKEN` | From @BotFather. Without it the instance runs and stores nothing. |
| `PUBLIC_URL` | The app's https URL. When set, Telegram delivers by webhook, which also wakes an instance that sleeps when idle; otherwise the bot polls. Render's `RENDER_EXTERNAL_URL` and DigitalOcean's `APP_URL` are read when it is not set. |
| `PORT` | 8080 when not set. |
| `SEARCH_SCAN` | How many of the newest messages `search_messages` opens. 5000 when not set. |

## How the messages are kept

On first start the instance makes a data key (X25519) and stores it wrapped with a key derived from `ENCRYPTION_SECRET`, in the same format the service uses for accounts without a passkey ([`worker/server-key.ts`](../worker/server-key.ts)). Each message is sealed with [`go/seal`](../go/seal) under an epoch from [`go/epochs`](../go/epochs), bound to its chat and message id. Search opens the newest messages in memory, since the database holds no readable text.

This protects a copied database or a lost backup: without `ENCRYPTION_SECRET` it opens nothing. It does not protect against whoever runs the instance: the server holds both the secret and the database. Chat titles, sender names and times are stored as they are, as in the service. The hosted service adds passkey protection, under which the server keeps no usable copy of the key between sessions.

## Hosting notes

- **Render** (free plan): the web service sleeps when idle and the webhook wakes it. The free database is deleted after 30 days; choose a paid plan to keep your messages.
- **Heroku**: Basic dyno and Essential Postgres, both paid. The bot polls; set `PUBLIC_URL` to switch to the webhook.
- **DigitalOcean**: replace the two placeholder secrets with long random values (`openssl rand -hex 32`) before deploying.
- **Railway**: create a project from this repository and add Postgres; [`railway.json`](../railway.json) sets the build. Set the variables above, with `DATABASE_URL` referencing the database.
- **Your machine**:

  ```sh
  export ENCRYPTION_SECRET=$(openssl rand -hex 32) ACCESS_TOKEN=$(openssl rand -hex 32) TELEGRAM_BOT_TOKEN=...
  docker compose up --build
  ```

  Without a public URL the bot polls, so it works behind NAT.

## Development

```sh
cd mvp
go test ./...                                   # unit tests
TEST_DATABASE_URL=postgres://... go test ./...  # and the database and end-to-end tests
```

## License

[FSL-1.1-ALv2](../LICENSE.md), like the rest of this repository.
