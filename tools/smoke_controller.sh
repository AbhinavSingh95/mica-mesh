#!/bin/sh
# CI runs this on an Intel Mac without an Agent. The default Controller
# must answer status, advertise no models and reject unlisted model IDs.
# Usage: tools/smoke_controller.sh PATH_TO_MICA_MESH
set -eu

cli=$1
work=$(mktemp -d)
mesh=127.0.0.1:${MICA_SMOKE_MESH_PORT:-15051}
api=127.0.0.1:${MICA_SMOKE_API_PORT:-18081}
# An empty home keeps any local configuration out of the check.
export HOME="$work"

pid=
cleanup() {
	if [ -n "$pid" ]; then
		kill -INT "$pid" 2>/dev/null || true
		wait "$pid" 2>/dev/null || true
	fi
	rm -rf "$work"
}
trap cleanup EXIT

fail() {
	echo "smoke check failed: $1" >&2
	[ ! -f "$work/controller.log" ] || cat "$work/controller.log" >&2
	exit 1
}

"$cli" version
"$cli" doctor --role controller --controller-listen "$mesh" --http-listen "$api" || fail "doctor --role controller"
# With no terminal on stdin, the controller command runs without the guided
# screen. --local keeps both listeners on loopback.
"$cli" controller --local --controller-listen "$mesh" --http-listen "$api" </dev/null 2>"$work/controller.log" &
pid=$!

tries=0
until "$cli" status --controller-address "$mesh" >"$work/status.txt" 2>/dev/null; do
	tries=$((tries + 1))
	[ "$tries" -lt 30 ] || fail "the Controller did not answer status within 30 s"
	sleep 1
done
cat "$work/status.txt"

curl -fsS "http://$api/v1/models" >"$work/models.json" || fail "GET /v1/models"
grep -Eq '"data"[[:space:]]*:[[:space:]]*\[[[:space:]]*\]' "$work/models.json" || fail "expected an empty model list"

code=$(curl -sS -o "$work/chat.json" -w '%{http_code}' "http://$api/v1/chat/completions" \
	-H 'Content-Type: application/json' \
	-d '{"model":"qwen2.5-0.5b-instruct-q4_k_m","messages":[{"role":"user","content":"Name a fruit."}]}')
[ "$code" = 404 ] || fail "chat completion for an unlisted model returned $code, want 404"
grep -q '"model_not_found"' "$work/chat.json" || fail "the 404 response does not say model_not_found"

echo "Controller smoke check passed."
