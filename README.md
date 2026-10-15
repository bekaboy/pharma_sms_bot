# Pharma SMS Bot

Telegram back-office for the httpSMS promotion system: organisation, product and
contact management, bulk CSV/XLSX imports, licence and product media, and
campaigns sent over SMS and/or Telegram direct messages.

## What talks to what

```
Admin ──Telegram──> Bot ──> Supabase (Postgres)   state
                        └─> R2                    licences + product images
                        └─> httpSMS API ──> Android phone ──> customer SMS
                                              customer reply ──> /inbound/sms
```

## Layout

| Path | Purpose |
|---|---|
| `cmd/bot` | Entry point: config, Telegram bot, dispatcher, inbound webhook |
| `internal/handlers` | Command and callback handlers, incl. admin CRUD and uploads |
| `internal/services` | Supabase client, campaign sender, dispatcher, channels, R2, httpSMS |
| `internal/migrations` | Embedded SQL, applied in order at boot and recorded in `schema_migrations` |
| `internal/importer` | CSV/XLSX parsing and staged import batching |
| `Dockerfile`, `Caddyfile`, `entrypoint.sh` | Container build and the single-port front proxy |

## Configuration

Copy `.env.example` to `.env` and fill it in. `.env` is gitignored and this
repository is public, so never commit it.

Two values are required before anything works:

- `INBOUND_SIGNING_KEY` — inbound replies are refused while unset.
- `HTTPSMS_FROM` — the registered sender number, which only exists once an
  Android phone is paired to the httpSMS API.

## Running locally

```sh
go build ./...
go test ./...
go run ./cmd/bot
```

## Deploying

Render's free web services need no credit card. A blueprint is not used here
because the httpSMS API is a separate repository; deploy this one as a Docker
web service.

The bot runs two listeners, and a platform exposes only one public port:

- `PORT_BOT` — telebot's webhook, default `18080`
- `INBOUND_LISTEN_ADDR` — inbound SMS, default `127.0.0.1:8081`

Caddy fronts both on `$PORT`, so `/health` and `/inbound/*` reach the inbound
listener and everything else reaches Telegram. `/health` must stay in the
platform's health check: it reports on the process, whereas the Telegram route
404s until the webhook is registered.

Note that Render's free tier spins a service down after 15 minutes idle and
shares 750 instance-hours per workspace, so a campaign in flight may see a cold
start.