#!/usr/bin/env bash
# 「[Opus 5.6] Run a command against a Firestore of its own: Google's emulator in the」
# 「[Opus 5.6] directory named first (nix build .#firestore-emulator), started on a loopback」
# 「[Opus 5.6] port nobody else uses, holding nothing, with FIRESTORE_EMULATOR_HOST naming」
# 「[Opus 5.6] it, and stopped when the command ends.」
#
#   「[Opus 5.6] scripts/with-firestore.sh result-firestore/bin cargo test -p ats-firestore」
set -euo pipefail

if [ $# -lt 2 ]; then
    echo "usage: $0 <firestore-emulator bin dir> <command...>" >&2
    exit 2
fi
bin=$(cd "$1" && pwd)
shift

dir=$(mktemp -d)
pid=""
stop() {
    if [ -n "$pid" ]; then
        kill "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
    fi
    rm -rf "$dir"
}
trap stop EXIT

free_port() {
    python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()'
}

# 「[Opus 5.6] free_port lets the port go before the emulator binds it, so something else can」
# 「[Opus 5.6] take it in between. An emulator that ended before it answered is started again」
# 「[Opus 5.6] on a fresh port, up to three times; its log is said each time.」
for attempt in 1 2 3; do
    port=$(free_port)
    "$bin/firestore-emulator" start --host=127.0.0.1 --port="$port" >"$dir/firestore.log" 2>&1 &
    pid=$!
    for _ in $(seq 1 600); do
        if curl --silent --fail --max-time 2 --output /dev/null "http://127.0.0.1:$port/"; then
            export FIRESTORE_EMULATOR_HOST="127.0.0.1:$port"
            "$@"
            exit
        fi
        kill -0 "$pid" 2>/dev/null || break
        sleep 0.1
    done
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
    pid=""
    echo "with-firestore: the emulator did not answer on port $port, attempt $attempt of 3" >&2
    cat "$dir/firestore.log" >&2
done
exit 1
