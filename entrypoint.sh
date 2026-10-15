#!/bin/sh
# Runs the Caddy front proxy alongside the bot and keeps them as one lifecycle.
#
# Caddy has to come up first: it is the public listener, so a request arriving
# before it binds would be refused even though the bot is already healthy.
set -e

caddy run --config /home/bot/Caddyfile &
caddy_pid=$!

/home/bot/bot &
bot_pid=$!

# Poll rather than using `wait -n`. Alpine's /bin/sh is busybox ash, which has
# no `wait -n`: it exits 127 immediately, so the loop below would report the
# pair as dead while both processes were still running and the container would
# exit out from under them.
while kill -0 "$caddy_pid" 2>/dev/null && kill -0 "$bot_pid" 2>/dev/null; do
	sleep 1
done

# One of the two is gone. Tear the other down and exit non-zero so the platform
# restarts the container rather than leaving it serving 502s from a proxy whose
# backend no longer exists.
echo "bot or proxy exited; shutting down" >&2
kill -TERM "$bot_pid" "$caddy_pid" 2>/dev/null || true
wait "$caddy_pid" 2>/dev/null || true
exit 1