package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
)

type videoFormat struct {
	pt     uint8
	mode   int
	params [][]byte
}

func offeredVideo(m *sdp.MediaDescription) (*videoFormat, bool) {
	if m.MediaName.Media != "video" || m.MediaName.Port.Value == 0 || strings.Join(m.MediaName.Protos, "/") != "RTP/AVP" {
		return nil, false
	}
	for _, a := range m.Attributes {
		fields := strings.Fields(a.Value)
		if a.Key != "rtpmap" || len(fields) != 2 || !strings.EqualFold(fields[1], "H264/90000") || !slices.Contains(m.MediaName.Formats, fields[0]) {
			continue
		}
		n, err := strconv.ParseUint(fields[0], 10, 7)
		if err != nil {
			continue
		}
		f := &videoFormat{pt: uint8(n)}
		for _, param := range m.Attributes {
			id, items, _ := strings.Cut(param.Value, " ")
			if param.Key != "fmtp" || id != fields[0] {
				continue
			}
			for _, item := range strings.Split(items, ";") {
				k, v, _ := strings.Cut(strings.TrimSpace(item), "=")
				switch strings.ToLower(k) {
				case "packetization-mode":
					f.mode, err = strconv.Atoi(v)
					if err != nil {
						f.mode = -1
					}
				case "sprop-parameter-sets":
					for _, val := range strings.Split(v, ",") {
						p, err := base64.StdEncoding.DecodeString(val)
						if err == nil && len(p) > 0 && (p[0]&31 == 7 || p[0]&31 == 8) {
							f.params = append(f.params, p)
						}
					}
				}
			}
		}
		if f.mode == 0 || f.mode == 1 {
			return f, true
		}
	}
	return nil, false
}

func answerSDP(offer []byte, ip netip.Addr, port int, session uint64) ([]byte, *videoFormat, error) {
	var in sdp.SessionDescription
	if err := in.Unmarshal(offer); err != nil {
		return nil, nil, err
	}
	if len(in.MediaDescriptions) == 0 {
		return nil, nil, errors.New("empty SDP offer")
	}
	out := &sdp.SessionDescription{
		Origin:      sdp.Origin{Username: "-", SessionID: session, SessionVersion: 1, NetworkType: "IN", AddressType: "IP4", UnicastAddress: ip.String()},
		SessionName: "DoorLink", ConnectionInformation: &sdp.ConnectionInformation{NetworkType: "IN", AddressType: "IP4", Address: &sdp.Address{Address: ip.String()}},
		TimeDescriptions: []sdp.TimeDescription{{}},
	}
	var chosen *videoFormat
	for _, m := range in.MediaDescriptions {
		name := m.MediaName
		name.Port = sdp.RangedPort{}
		if len(name.Formats) == 0 {
			return nil, nil, errors.New("invalid media formats")
		}
		accepted := &sdp.MediaDescription{MediaName: name}
		_, recvOnly := m.Attribute("recvonly")
		_, inactive := m.Attribute("inactive")
		if f, ok := offeredVideo(m); ok && chosen == nil && !recvOnly && !inactive {
			chosen = f
			id := strconv.Itoa(int(f.pt))
			accepted.MediaName.Port.Value = port
			accepted.MediaName.Formats = []string{id}
			accepted.WithValueAttribute("rtpmap", id+" H264/90000")
			accepted.WithValueAttribute("fmtp", fmt.Sprintf("%s packetization-mode=%d", id, f.mode))
			accepted.WithPropertyAttribute("recvonly")
		}
		out.MediaDescriptions = append(out.MediaDescriptions, accepted)
	}
	data, err := out.Marshal()
	return data, chosen, err
}

// Only publish an independently decodable start. A loss after the first IDR
// ends the useful prefix, so a later call can never finish this recording.
func receiveVideo(sock *net.UDPConn, peer netip.Addr, format *videoFormat) recording {
	return decodeVideo(format, func(buf []byte) (int, error) {
		for {
			n, from, err := sock.ReadFromUDPAddrPort(buf)
			if err != nil || from.Addr().Unmap() == peer {
				return n, err
			}
		}
	})
}

func decodeVideo(format *videoFormat, nextPacket func([]byte) (int, error)) recording {
	dec := rtph264.Decoder{PacketizationMode: format.mode}
	if err := dec.Init(); err != nil {
		return recording{}
	}
	var data bytes.Buffer
	var movie movie
	var previousMarker bool
	var previousTimestamp uint32
	var sps, pps []byte
	var seq uint16
	var ssrc uint32
	bound := false
	saveParam := func(n []byte) {
		switch n[0] & 31 {
		case 7:
			sps = bytes.Clone(n)
		case 8:
			pps = bytes.Clone(n)
		}
	}
	for _, n := range format.params {
		saveParam(n)
	}
	buf := make([]byte, 65535)
	const maxBytes = 32 << 20
	prefix := []byte{0, 0, 0, 1}
	for {
		n, err := nextPacket(buf)
		if err != nil {
			break
		}
		var p rtp.Packet
		if p.Unmarshal(buf[:n]) != nil || p.Version != 2 || p.PayloadType != format.pt {
			continue
		}
		if bound {
			if p.SSRC != ssrc || int16(p.SequenceNumber-seq) <= 0 {
				continue
			}
			if !previousMarker && previousTimestamp != p.Timestamp {
				movie.unusable = true
			}
			if p.SequenceNumber != seq+1 && data.Len() > 0 {
				break
			}
		}
		previousTimestamp = p.Timestamp
		previousMarker = p.Marker
		bound = true
		ssrc = p.SSRC
		seq = p.SequenceNumber
		// The decoder retains fragment slices across UDP reads.
		p.Payload = bytes.Clone(p.Payload)
		au, err := dec.Decode(&p)
		if err != nil {
			if !errors.Is(err, rtph264.ErrMorePacketsNeeded) && data.Len() > 0 {
				break
			}
			continue
		}
		idr := false
		size := 0
		for _, nal := range au {
			if len(nal) == 0 {
				continue
			}
			saveParam(nal)
			idr = idr || nal[0]&31 == 5
			size += len(nal) + len(prefix)
		}
		if data.Len() == 0 {
			if !idr || len(sps) == 0 || len(pps) == 0 {
				continue
			}
			if size+len(sps)+len(pps)+8 > maxBytes {
				break
			}
			for _, p := range [][]byte{sps, pps} {
				data.Write(prefix)
				data.Write(p)
			}
		}
		if data.Len()+size > maxBytes {
			break
		}
		movie.add(p.Timestamp, au, sps, pps)
		for _, nal := range au {
			if len(nal) > 0 {
				data.Write(prefix)
				data.Write(nal)
			}
		}
	}
	return movie.recording(data.Bytes())
}
