package main

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const discoveryGroup = "238.9.9.1"
const maxDiscoveryPacket = 2048

type discoveryEvent struct {
	XMLName xml.Name `xml:"event"`
	Active  string   `xml:"active"`
	Type    string   `xml:"type"`
	ID      string   `xml:"id,omitempty"`
	Version string   `xml:"version,omitempty"`
	URL     string   `xml:"url,omitempty"`
}

type discoveryStatus struct {
	Listening bool      `json:"listening"`
	Responses uint64    `json:"responses"`
	LastReply time.Time `json:"last_response_at,omitempty"`
}

// The door queries the resident ID before sending a direct SIP INVITE. Only
// known doors asking for this household receive an address; no control occurs.
func (s *station) discoveryReply(data []byte, peer netip.AddrPort) []byte {
	if len(data) == 0 || len(data) > maxDiscoveryPacket || !peer.IsValid() || peer.Port() == 0 {
		return nil
	}
	known := false
	for _, contact := range s.cfg.Device.Stations {
		_, address, _ := identity(contact.SIP)
		if address.Addr() == peer.Addr().Unmap() {
			known = true
			break
		}
	}
	if !known {
		return nil
	}
	user, _, _ := identity(s.cfg.Device.SIP)
	var request discoveryEvent
	decoder := xml.NewDecoder(bytes.NewReader(data))
	if decoder.Decode(&request) != nil || request.Active != "discover" || request.Type != "req" || request.ID != user || request.Version != "1" {
		return nil
	}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		space, ok := token.(xml.CharData)
		if err != nil || !ok || strings.TrimSpace(string(space)) != "" {
			return nil
		}
	}
	reply, err := xml.MarshalIndent(discoveryEvent{Active: "discover", Type: "ack", URL: "sip:" + s.cfg.Device.SIP}, "", "\t")
	if err != nil {
		return nil
	}
	return reply
}

func discoveryInterface(local netip.Addr) (*net.Interface, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	for _, iface := range interfaces {
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			prefix, err := netip.ParsePrefix(address.String())
			if err == nil && (prefix.Addr().Unmap() == local || (local.IsLoopback() && iface.Flags&net.FlagLoopback != 0 && prefix.Contains(local))) {
				return &iface, nil
			}
		}
	}
	return nil, errors.New("resident address has no local interface")
}

func discoveryPacketInfo(conn *net.UDPConn) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var optionErr error
	if err = raw.Control(func(fd uintptr) { optionErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_PKTINFO, 1) }); err != nil {
		return err
	}
	return optionErr
}

func discoveryOnInterface(oob []byte, index int) bool {
	controls, err := unix.ParseSocketControlMessage(oob)
	if err != nil {
		return false
	}
	for _, c := range controls {
		if c.Header.Level == unix.IPPROTO_IP && c.Header.Type == unix.IP_PKTINFO && len(c.Data) >= unix.SizeofInet4Pktinfo {
			return int(binary.NativeEndian.Uint32(c.Data[:4])) == index
		}
	}
	return false
}

func (s *station) startDiscovery() (func(), error) {
	_, address, _ := identity(s.cfg.Device.SIP)
	local := address.Addr()
	iface, err := discoveryInterface(local)
	if err != nil {
		return nil, err
	}
	group, err := net.ListenMulticastUDP("udp4", iface, &net.UDPAddr{IP: net.ParseIP(discoveryGroup), Port: 8400})
	if err != nil {
		return nil, err
	}
	broadcast, err := net.ListenUDP("udp4", &net.UDPAddr{Port: 8420})
	if err != nil {
		group.Close()
		return nil, err
	}
	for _, conn := range []*net.UDPConn{group, broadcast} {
		if err = discoveryPacketInfo(conn); err != nil {
			group.Close()
			broadcast.Close()
			return nil, err
		}
	}
	info := unix.Inet4Pktinfo{Ifindex: int32(iface.Index), Spec_dst: local.As4()}
	source := unix.PktInfo4(&info)
	var workers sync.WaitGroup
	for _, conn := range []*net.UDPConn{group, broadcast} {
		workers.Add(1)
		go func(conn *net.UDPConn) {
			defer workers.Done()
			data, oob := make([]byte, maxDiscoveryPacket+1), make([]byte, 128)
			for {
				n, cn, flags, peer, err := conn.ReadMsgUDPAddrPort(data, oob)
				if err != nil {
					return
				}
				if flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 || !discoveryOnInterface(oob[:cn], iface.Index) {
					continue
				}
				reply := s.discoveryReply(data[:n], peer)
				if reply == nil {
					continue
				}
				// Both discovery ports reply from the household's UDP 8400 address.
				if _, _, err = group.WriteMsgUDPAddrPort(reply, source, peer); err == nil {
					s.mu.Lock()
					s.discovery.Responses++
					s.discovery.LastReply = time.Now().UTC()
					s.mu.Unlock()
				}
			}
		}(conn)
	}
	s.mu.Lock()
	s.discovery.Listening = true
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			group.Close()
			broadcast.Close()
			workers.Wait()
			s.mu.Lock()
			s.discovery.Listening = false
			s.mu.Unlock()
		})
	}, nil
}
