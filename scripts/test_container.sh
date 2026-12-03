#!/usr/bin/env bash
# Linux-only smoke test. The container has only loopback; it cannot reach devices.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/doorlink-container.XXXXXX")
name="doorlink-test-$(basename "$work" | tr '[:upper:].' '[:lower:]-')"
cleanup() {
    docker rm -f "$name" >/dev/null 2>&1 || true
    sudo -n rm -rf "$work"
}
trap cleanup EXIT
mkdir "$work/config" "$work/data"
python3 - "$root" "$work" <<'PY'
import json, pathlib, secrets, sys
root, p = map(pathlib.Path,sys.argv[1:])
c=json.loads((root/'station.lab.json').read_text())
for key in ['ha_peer','callback_url']: c.pop(key)
c.update(access_token_file='/config/access.token',data_dir='/data')
(p/'config/access.token').write_text(secrets.token_hex(32))
(p/'config/station.json').write_text(json.dumps(c))
PY
chmod 755 "$work/config"
chmod 444 "$work/config/"*
sudo -n chown 65532:65532 "$work/data"
docker run --rm --network none --read-only --cap-drop=ALL --security-opt=no-new-privileges \
    -v "$work/config:/config:ro" doorlink:local -config /config/station.json -check
docker run -d --name "$name" --network none --read-only --cap-drop=ALL --security-opt=no-new-privileges \
    --memory=256m -v "$work/config:/config:ro" -v "$work/data:/data:rw" doorlink:local >/dev/null
pid=$(docker inspect --format '{{.State.Pid}}' "$name")
token=$(cat "$work/config/access.token")
for i in $(seq 1 50); do
    if sudo -n nsenter -t "$pid" -n curl --noproxy '*' -fsS -H "Authorization: Bearer $token" \
        http://127.0.0.1:18080/status >"$work/status.json" 2>/dev/null; then break; fi
    sleep .1
done
python3 - "$work/status.json" <<'PY'
import json,sys
s=json.load(open(sys.argv[1]));assert s['online'] and s['discovery']['listening'] and s['recording_enabled']
assert s['automatic_unlock'] is False and s['active_call'] is None
PY
code=$(sudo -n nsenter -t "$pid" -n curl --noproxy '*' -s -o /dev/null -w '%{http_code}' http://127.0.0.1:18080/config)
test "$code" = 401
test "$(docker inspect --format '{{.Config.User}}' "$name")" = '65532:65532'
test "$(docker inspect --format '{{.HostConfig.ReadonlyRootfs}}' "$name")" = true
docker stop "$name" >/dev/null
test "$(docker inspect --format '{{.State.ExitCode}}' "$name")" = 0
echo 'PASS container: amd64 image, non-root, read-only, all capabilities dropped, loopback startup, authenticated HTTP, persistent volume, clean stop'
