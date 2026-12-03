package main

import (
	"bytes"
	"encoding/xml"
	"golang.org/x/sys/unix"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func discoveryFixture() *station {
	return &station{cfg: Config{Device: Device{SIP: "resident@127.0.0.2:15060", Stations: []Contact{{SIP: "entrance@127.0.0.3:5060"}}}}}
}

var discoveryQuery = []byte("<event>\n\t<active>discover</active>\n\t<type>req</type>\n\t<id>resident</id>\n\t<version>1</version>\n</event>")

func TestDiscoveryHouseholdBoundary(t *testing.T) {
	s := discoveryFixture()
	peer := netip.MustParseAddrPort("127.0.0.3:8400")
	var reply discoveryEvent
	if xml.Unmarshal(s.discoveryReply(discoveryQuery, peer), &reply) != nil || reply.Type != "ack" || reply.Active != "discover" || reply.URL != "sip:resident@127.0.0.2:15060" {
		t.Fatalf("wrong response: %+v", reply)
	}
	for name, data := range map[string][]byte{
		"other-house":       bytes.ReplaceAll(discoveryQuery, []byte("resident"), []byte("another")),
		"unknown-version":   bytes.ReplaceAll(discoveryQuery, []byte("<version>1"), []byte("<version>2")),
		"ack":               bytes.ReplaceAll(discoveryQuery, []byte("<type>req"), []byte("<type>ack")),
		"broadcast-command": bytes.ReplaceAll(discoveryQuery, []byte("discover"), []byte("broadcast_data")),
		"malformed":         []byte("<event>"),
		"extra-root":        append(append([]byte{}, discoveryQuery...), []byte("<event/>")...),
		"oversized":         []byte(strings.Repeat(" ", maxDiscoveryPacket+1)),
	} {
		t.Run(name, func(t *testing.T) {
			if s.discoveryReply(data, peer) != nil {
				t.Fatal("out-of-scope response")
			}
		})
	}
	if s.discoveryReply(discoveryQuery, netip.MustParseAddrPort("127.0.0.4:8400")) != nil {
		t.Fatal("unknown peer answered")
	}
	info := unix.PktInfo4(&unix.Inet4Pktinfo{Ifindex: 12})
	if !discoveryOnInterface(info, 12) || discoveryOnInterface(info, 13) || discoveryOnInterface(nil, 12) {
		t.Fatal("interface scope not enforced")
	}
}

func TestDiscoverySocketsAndSource(t *testing.T) {
	s := discoveryFixture()
	stop, err := s.startDiscovery()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 3)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	buf := make([]byte, 2048)
	for _, port := range []uint16{8400, 8420} {
		if _, err = peer.WriteToUDPAddrPort(discoveryQuery, netip.AddrPortFrom(netip.MustParseAddr("127.0.0.2"), port)); err != nil {
			t.Fatal(err)
		}
		peer.SetReadDeadline(time.Now().Add(time.Second))
		n, from, err := peer.ReadFromUDPAddrPort(buf)
		if err != nil {
			t.Fatal(err)
		}
		if from != netip.MustParseAddrPort("127.0.0.2:8400") {
			t.Fatalf("reply source %v", from)
		}
		var event discoveryEvent
		if xml.Unmarshal(buf[:n], &event) != nil || event.URL != "sip:resident@127.0.0.2:15060" {
			t.Fatal("invalid acknowledgement")
		}
	}
	stop()
	stop()
	s.mu.Lock()
	state := s.discovery
	s.mu.Unlock()
	if state.Listening || state.Responses != 2 || state.LastReply.IsZero() {
		t.Fatalf("unexpected discovery state %+v", state)
	}
	for _, port := range []int{8400, 8420} {
		c, e := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
		if e != nil {
			t.Fatal("socket leaked", e)
		}
		c.Close()
	}
}
