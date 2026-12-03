#!/usr/bin/env bash
# Synthetic media and loopback-only peers. No building network is reachable.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
export PYTHONDONTWRITEBYTECODE=1
if [[ ${1:-} == --loopback ]]; then
    test "$(ip -o link show | wc -l)" -eq 1
    work=$2
    export DOORLINK_TOKEN
    DOORLINK_TOKEN=$(cat "$work/access.token")
    "$work/doorlink" -config "$work/station.json" >"$work/station.log" 2>&1 &
    pid=$!
    trap 'kill "$pid" 2>/dev/null || true' EXIT
    for i in $(seq 1 50); do
        if curl --noproxy '*' -fsS -H "Authorization: Bearer $DOORLINK_TOKEN" http://127.0.0.1:18080/status >/dev/null 2>&1; then break; fi
        sleep .1
    done
    python3 "$root/test_session.py" "$work/reference.h264" "$work/output.h264"
    python3 - <<'PY'
import json, os, urllib.request
r=urllib.request.Request('http://127.0.0.1:18080/recordings',headers={'Authorization':'Bearer '+os.environ['DOORLINK_TOKEN']})
with urllib.request.urlopen(r) as response: records=json.load(response)
assert any(r['video'] for r in records), records
assert any(not r['video'] for r in records), records
print('PASS persistent recordings, including calls without usable video')
PY
    kill "$pid"
    wait "$pid"
    trap - EXIT
    exit 0
fi
work=$(mktemp -d "${TMPDIR:-/tmp}/doorlink.XXXXXX")
trap 'rm -rf "$work"' EXIT
cd "$root"
go build -race -o "$work/doorlink" .
python3 - "$work" <<'PY'
import json, pathlib, secrets, sys
p=pathlib.Path(sys.argv[1]); c=json.loads(pathlib.Path('station.lab.json').read_text())
(p/'access.token').write_text(secrets.token_hex(32))
c.update(access_token_file=str(p/'access.token'),data_dir=str(p/'recordings'))
(p/'station.json').write_text(json.dumps(c))
PY
ffmpeg -v error -nostdin -f lavfi -i testsrc2=size=320x240:rate=25 -frames:v 174 -threads 1 \
    -c:v libx264 -pix_fmt yuv420p -bf 0 -g 25 -f h264 "$work/reference.h264"
ffmpeg -v error -xerror -nostdin -i "$work/reference.h264" -an -f framemd5 "$work/source.md5"
sudo -n unshare --net bash -ec 'ip link set lo up; exec runuser -u "$1" -- "$2" --loopback "$3"' \
    net "$(id -un)" "$root/scripts/rehearse.sh" "$work"
ffmpeg -v error -xerror -nostdin -i "$work/output.mp4" -an -f framemd5 "$work/movie.md5"
cmp "$work/source.md5" "$work/movie.md5"
if rg -q 'DATA RACE' "$work/station.log"; then cat "$work/station.log"; exit 1; fi
ffprobe -v error -select_streams v:0 -show_entries stream=nb_frames,duration -of compact "$work/output.mp4"
echo "PASS: decoded MP4 frame hashes exactly match the 174-frame synthetic source"
