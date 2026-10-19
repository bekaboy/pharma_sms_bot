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

# Forward the platform's stop signal to both children and wait for the bot to
# finish.
#
# This shell is PID 1, so SIGTERM on shutdown is delivered here, not to the bot.
# Without a trap the shell died on the signal, the children were orphaned, and
# the bot was killed outright when the grace period expired -- never running the
# drain it has. Every deploy therefore cut in-flight sends, stranding rows in
# 'sending' that the next run reclaimed and sent again, which is a duplicate
# paid message to a real recipient. The bot's drain finishes the current
# recipient, stops claiming, and closes the database cleanly; it needs the
# signal to start.
shutdown() {
	echo "shutdown signal received; draining" >&2
	kill -TERM "$bot_pid" 2>/dev/null || true
	kill -TERM "$caddy_pid" 2>/dev/null || true

	# Wait for the bot first. Caddy exits on its own signal and the order here
	# only decides what the logs look like, but waiting on the bot is what makes
	# the drain complete before the container goes away.
	wait "$bot_pid" 2>/dev/null || true
	wait "$caddy_pid" 2>/dev/null || true

	echo "drained; exiting" >&2
	exit 0
}
trap shutdown TERM INT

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
