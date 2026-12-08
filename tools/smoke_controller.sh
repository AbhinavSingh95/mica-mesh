#!/bin/sh
# Checks a built CLI in the Controller role with no Agent. Doctor must pass,
# because the Controller needs no Apple silicon. Then a Controller starts and the
# script checks what an application sees: status answers, the model list works,
# and inference is refused with 503 because no Agent is ready. CI runs it on an
# Intel Mac.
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
grep -q '"qwen2.5-0.5b-instruct-q4_k_m"' "$work/models.json" || fail "the model list does not name the pinned model"

code=$(curl -sS -o "$work/chat.json" -w '%{http_code}' "http://$api/v1/chat/completions" \
	-H 'Content-Type: application/json' \
	-d '{"model":"qwen2.5-0.5b-instruct-q4_k_m","messages":[{"role":"user","content":"Name a fruit."}]}')
[ "$code" = 503 ] || fail "chat completion with no Agent returned $code, want 503"
grep -q '"mesh_unavailable"' "$work/chat.json" || fail "the 503 response does not say mesh_unavailable"

echo "Controller smoke check passed."
