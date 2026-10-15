# syntax=docker/dockerfile:1

FROM golang:1.25-alpine AS builder

WORKDIR /src

# Dependencies first so the module cache survives source edits.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# The migrations directory is embedded with go:embed, so it has to be present
# in the build context rather than copied in as runtime data.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-s -w" -o /out/bot ./cmd/bot

FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata caddy

RUN addgroup -S bot && adduser -S -G bot bot
USER bot
WORKDIR /home/bot

COPY --from=builder --chown=bot:bot /out/bot ./bot

# The bot serves two listeners: telebot's webhook on PORT_BOT and the inbound
# SMS receiver on INBOUND_LISTEN_ADDR. A platform like Render exposes exactly
# one public port, so Caddy fronts both on $PORT and keeps them on distinct
# paths. /health is served by the inbound mux, which is the component that
# actually reports on process health.
ENV PORT=10000
ENV PORT_BOT=18080
ENV INBOUND_LISTEN_ADDR=127.0.0.1:8081

COPY --chown=bot:bot --chmod=755 Caddyfile entrypoint.sh /home/bot/

EXPOSE 10000

# Go resolves the zone database through the system one; without this the
# campaign quiet-hours logic and log timestamps drift.
ENV ZONEINFO=/usr/share/zoneinfo

ENTRYPOINT ["/home/bot/entrypoint.sh"]