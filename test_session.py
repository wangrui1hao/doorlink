"""Exercise the installed lab profile using loopback and an Annex B H.264 sample."""
import argparse
import os
import http.server
import json
import pathlib
import queue
import re
import socket
import struct
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid

BASE = "http://127.0.0.1:18080"
PEER = ("127.0.0.2", 15060)
SOURCE = ("127.0.0.3", 15061)
OFFER = ("v=0\r\no=- 1 1 IN IP4 127.0.0.3\r\ns=Lab\r\nc=IN IP4 127.0.0.3\r\n"
         "t=0 0\r\nm=audio 20001 RTP/AVP 0\r\nm=video 20002 RTP/AVP 101\r\n"
         "a=rtpmap:101 H264/90000\r\na=fmtp:101 packetization-mode=1\r\n")


# Synthetic offer with the audio/video payload mapping found in the V3 firmware.
V3_OFFER = ("v=0\r\no=- 1 1 IN IP4 127.0.0.3\r\ns=dnake\r\nc=IN IP4 127.0.0.3\r\n"
            "t=0 0\r\nm=audio 20001 RTP/AVP 0 101\r\na=rtpmap:0 PCMU/8000/1\r\n"
            "a=rtpmap:101 telephone-event/8000/1\r\nm=video 20002 RTP/AVP 102\r\n"
            "a=rtpmap:102 H264/90000\r\na=fmtp:102 profile-level-id=42001F; packetization-mode=1\r\n")


def api(path, form=None, status=200):
    body = urllib.parse.urlencode(form).encode() if form is not None else None
    try:
        req = urllib.request.Request(BASE + path, data=body)
        if os.environ.get("DOORLINK_TOKEN"):
            req.add_header("Authorization", "Bearer " + os.environ["DOORLINK_TOKEN"])
        with urllib.request.urlopen(req, timeout=3) as res:
            assert res.status == status, (res.status, status)
            return res.read()
    except urllib.error.HTTPError as exc:
        assert exc.code == status, (exc.code, status)
        return exc.read()


def request(sock, method, call_id, to, *, body="", seq=1, branch=None):
    uri = "sip:resident@127.0.0.2:15060"
    branch = branch or uuid.uuid4().hex
    headers = [f"{method} {uri} SIP/2.0",
               f"Via: SIP/2.0/UDP 127.0.0.3:15061;branch=z9hG4bK{branch};rport",
               "From: <sip:entrance@127.0.0.3:15061>;tag=lab",
               f"To: {to}", f"Call-ID: {call_id}", f"CSeq: {seq} {method}",
               "Contact: <sip:entrance@127.0.0.3:15061>", "Max-Forwards: 5"]
    if body:
        headers.append("Content-Type: application/sdp")
    headers.append(f"Content-Length: {len(body.encode())}")
    sock.sendto(("\r\n".join(headers) + "\r\n\r\n" + body).encode(), PEER)


def response(sock, code, *, allow_provisional=True):
    while True:
        data = sock.recv(8192).decode()
        actual = int(data.split(" ", 2)[1])
        if allow_provisional and actual in (100, 101) and code >= 180:
            continue
        assert actual == code, data.splitlines()[0]
        return data


def nal_units(raw):
    return [p for p in re.split(b"\x00\x00\x00\x01|\x00\x00\x01", raw) if p]


class LateVideoTail:
    """Deliver the last three datagrams after BYE, as seen at the building entrance."""
    def __init__(self, sock):
        self.sock = sock
        self.held = []

    def sendto(self, data, addr):
        self.held.append((data, addr))
        if len(self.held) > 3:
            self.sock.sendto(*self.held.pop(0))

    def flush(self):
        for packet in self.held:
            self.sock.sendto(*packet)
        self.held.clear()


def send_video(sock, port, raw, *, frozen_clock=False, payload_type=101):
    nals = nal_units(raw)
    seq, ts = 65530, 0xfffff000
    for nal in nals:
        typ = nal[0] & 31
        if len(nal) <= 1050:
            payloads = [nal]
        else:
            chunks = [nal[i:i+1048] for i in range(1, len(nal), 1048)]
            payloads = [bytes([(nal[0] & 0xe0) | 28, typ | (128 if i == 0 else 0)
                               | (64 if i == len(chunks)-1 else 0)]) + chunk
                        for i, chunk in enumerate(chunks)]
        for i, payload in enumerate(payloads):
            marker = i == len(payloads)-1
            sock.sendto(struct.pack("!BBHII", 128, payload_type | (128 if marker else 0),
                                    seq, ts, 42) + payload, ("127.0.0.2", port))
            seq = (seq + 1) & 65535
            time.sleep(.00025)
        if typ in (1, 5) and not frozen_clock:
            ts = (ts + 3600) & 0xffffffff


def check_tail_overlap(sock, events, video):
    """A finishing recording must neither reject nor publish into the following call."""
    def begin():
        cid = uuid.uuid4().hex
        to = "<sip:resident@127.0.0.2:15060>"
        request(sock, "INVITE", cid, to, body=OFFER)
        response(sock, 180)
        ok = response(sock, 200)
        to = re.search(r"(?im)^to: (.+)$", ok)[1].strip()
        port = int(re.search(r"m=video (\d+) RTP/AVP 101", ok)[1])
        request(sock, "ACK", cid, to)
        assert events.get(timeout=3)["call_id"] == [cid]
        return cid, to, port

    time.sleep(1.05)
    first, to, port = begin()
    send_video(sock, port, video)
    time.sleep(.03)
    request(sock, "BYE", first, to, seq=2)
    response(sock, 200)
    time.sleep(.012)
    second, to, _ = begin()
    time.sleep(.15)
    api("/playback/info", status=404)
    request(sock, "INVITE", uuid.uuid4().hex, "<sip:resident@127.0.0.2:15060>", body=OFFER)
    response(sock, 486)
    request(sock, "BYE", second, to, seq=2)
    response(sock, 200)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("annexb", type=pathlib.Path)
    parser.add_argument("output", type=pathlib.Path)
    args = parser.parse_args()
    events = queue.Queue()

    class Callback(http.server.BaseHTTPRequestHandler):
        def do_POST(self):
            assert self.path == "/api/doorlink/lab"
            fields = urllib.parse.parse_qs(self.rfile.read(
                int(self.headers["Content-Length"])).decode())
            events.put(fields)
            self.send_response(200)
            self.end_headers()

        def log_message(self, *args):
            pass

    assert json.loads(api("/config"))["sip"] == "resident@127.0.0.2:15060"
    assert json.loads(api("/status"))["online"]
    api("/", {"event": "doorlink", "data": json.dumps({"api": "/api/doorlink/lab"})})
    api("/", {"event": "doorlink", "data": json.dumps({"api": "/elsewhere"})}, 400)
    api("/", {"event": "unlock", "from": "resident@127.0.0.2:15060", "family": "1",
              "to": "entrance@127.0.0.3:15061"}, 503)
    with http.server.ThreadingHTTPServer(("127.0.0.1", 18081), Callback) as server, socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
        threading.Thread(target=server.serve_forever, daemon=True).start()
        sock.bind(SOURCE)
        sock.settimeout(3)
        source = args.annexb.read_bytes()
        for raw, frozen, offer, pt, seq in (
            (source, False, V3_OFFER, 102, 20),
            (b"", False, OFFER, 101, 1),
            (source, True, OFFER, 101, 3),
        ):
            if frozen:
                time.sleep(1.05)
            cid, branch = uuid.uuid4().hex, uuid.uuid4().hex
            to = "<sip:resident@127.0.0.2:15060>"
            request(sock, "INVITE", cid, to, body=offer, branch=branch, seq=seq)
            trying, establishing, early, ok = (
                response(sock, code, allow_provisional=False) for code in (100, 101, 180, 200)
            )
            for msg in (trying, establishing, early, ok):
                assert re.search(rf"(?im)^call-id: {cid}\r?$", msg)
                assert re.search(rf"(?im)^cseq: {seq} INVITE\r?$", msg)
            assert not trying.split("\r\n\r\n", 1)[1]
            assert not establishing.split("\r\n\r\n", 1)[1]
            assert early.split("\r\n\r\n", 1)[1] == ok.split("\r\n\r\n", 1)[1]
            for msg in (early, ok):
                assert "c=IN IP4 127.0.0.2" in msg
                assert re.search(r"o=\S+ \d+ \d+ IN IP4 127\.0\.0\.2", msg)
            to = re.search(r"(?im)^to: (.+)$", ok)[1].strip()
            port = int(re.search(rf"m=video (\d+) RTP/AVP {pt}\r?$", ok, re.M)[1])
            request(sock, "ACK", cid, to, seq=seq)
            assert events.get(timeout=3) == {"event": ["ring"], "from": ["entrance@127.0.0.3:15061"],
                                             "to": ["resident@127.0.0.2:15060"], "call_id": [cid]}
            api("/playback/info", status=404)
            tail = LateVideoTail(sock) if raw and not frozen else None
            if raw:
                send_video(tail or sock, port, raw, frozen_clock=frozen, payload_type=pt)
            time.sleep(.1)
            request(sock, "BYE", cid, to, seq=seq + 1)
            response(sock, 200)
            if tail:
                time.sleep(.044)
                tail.flush()
            time.sleep(.15)
            if raw:
                info = json.loads(api("/playback/info"))
                video = api("/playback")
                assert info["size"] == len(video) and re.fullmatch(
                    r"\d+\.h264", info["filename"])
                assert json.loads(api("/playback/info")) == info
                expected = [p for p in nal_units(raw) if p[0] & 31 in (1, 5)]
                actual = [p for p in nal_units(video) if p[0] & 31 in (1, 5)]
                assert expected and actual == expected, "RTP changed encoded picture data"
                if frozen:
                    assert info["mp4_size"] == 0
                    api("/playback/mp4", status=404)
                    continue
                args.output.write_bytes(video)
                assert info["mp4_size"] > 0 and info["call_id"] == cid
                meta = json.loads(api("/playback/mp4/info"))
                movie = api("/playback/mp4")
                assert len(movie) == meta["size"] == info["mp4_size"]
                assert meta["filename"].endswith(".mp4") and meta["call_id"] == cid
                args.output.with_suffix(".mp4").write_bytes(movie)
            else:
                api("/playback", status=404)
                api("/playback/mp4", status=404)
        check_tail_overlap(sock, events, source)
        server.shutdown()
        assert events.empty()
    print("PASS: SIP 100/101/180/200, H.264 payload 101/102, ACK/BYE, HA callback, H.264 RTP fragmentation, no stale clip, direct MP4, invalid RTP clock fallback")


if __name__ == "__main__":
    main()
