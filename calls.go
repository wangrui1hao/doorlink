package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

type call struct {
	id, from  string
	when      time.Time
	started   int64
	dialog    *sipgo.DialogServerSession
	byeOnce   sync.Once
	byeErr    error
	finishing bool // guarded by station.mu
}

// On the installed V3 station the last RTP datagram arrived 44 ms after BYE.
// This deadline is absolute; further packets do not extend the call.
const mediaTail = 100 * time.Millisecond

// Keep raw SIP identifiers out of the journal while allowing the field recorder
// to match an acknowledgement to the same call on the wire.
func (c *call) trace(event string) {
	key := sha256.Sum256([]byte(c.id))
	log.Printf("field_call %x %s", key[:8], event)
}

func reject(req *sip.Request, tx sip.ServerTransaction, code int, reason string) {
	if tx != nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, code, reason, nil))
	}
}

func (s *station) sipServer(ctx context.Context) (<-chan error, func(), error) {
	user, addr, _ := identity(s.cfg.Device.SIP)
	ua, err := sipgo.NewUA(sipgo.WithUserAgent("DnakeVoip v1.0"))
	if err != nil {
		return nil, nil, err
	}
	client, err := sipgo.NewClient(ua, sipgo.WithClientAddr(addr.String()), sipgo.WithClientNAT())
	if err != nil {
		ua.Close()
		return nil, nil, err
	}
	s.native.client = client
	server, err := sipgo.NewServer(ua)
	if err != nil {
		ua.Close()
		return nil, nil, err
	}
	dialogsContact := sip.Uri{Scheme: "sip", User: user, Host: addr.Addr().String(), Port: int(addr.Port())}
	dialogs := sipgo.NewDialogServerCache(client, sip.ContactHeader{Address: dialogsContact})
	peers := map[netip.Addr]Contact{}
	for _, c := range s.cfg.Device.Stations {
		_, a, _ := identity(c.SIP)
		peers[a.Addr()] = c
	}
	match := func(req *sip.Request) (Contact, netip.Addr, bool) {
		remote, err := netip.ParseAddrPort(req.Source())
		c, ok := peers[remote.Addr()]
		if err != nil || !ok || req.From() == nil || req.To() == nil || req.Recipient.User != user ||
			req.Recipient.Host != addr.Addr().String() {
			return c, remote.Addr(), false
		}
		stationUser, _, _ := identity(c.SIP)
		return c, remote.Addr(), req.From().Address.User == stationUser
	}
	server.OnOptions(func(r *sip.Request, t sip.ServerTransaction) {
		if _, _, ok := match(r); ok {
			reject(r, t, 200, "OK")
		}
	})
	server.OnInvite(func(r *sip.Request, t sip.ServerTransaction) {
		if ctx.Err() != nil {
			reject(r, t, 503, "Service stopping")
			return
		}
		c, ip, ok := match(r)
		if !ok {
			return
		}
		// A terminating BYE must go only to this paired station.
		if r.CallID() == nil || r.Contact() == nil || r.Contact().Address.Host != ip.String() || len(r.GetHeaders("Record-Route")) > 0 {
			reject(r, t, 400, "Invalid contact")
			return
		}
		s.invite(ctx, addr.Addr(), ip, c, r, t, dialogs)
	})
	server.OnAck(func(r *sip.Request, t sip.ServerTransaction) {
		if _, _, ok := match(r); ok {
			_ = dialogs.ReadAck(r, t)
		}
	})
	server.OnBye(func(r *sip.Request, t sip.ServerTransaction) {
		if _, _, ok := match(r); ok {
			if dialogs.ReadBye(r, t) != nil {
				reject(r, t, 481, "Unknown dialog")
			}
		}
	})
	socket, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(addr))
	if err != nil {
		ua.Close()
		return nil, nil, err
	}
	closeDiscovery, err := s.startDiscovery()
	if err != nil {
		socket.Close()
		ua.Close()
		return nil, nil, err
	}
	closeSocket := func() { closeDiscovery(); socket.Close(); ua.Close() }
	done := make(chan error, 1)
	go func() { done <- server.ServeUDP(socket) }()
	// Binding alone is not readiness: manual control reuses the SIP transport's
	// socket pool. Expose HTTP only after that pool owns the bound listener.
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	timeout := time.NewTimer(time.Second)
	defer timeout.Stop()
	for {
		if conn, err := ua.TransportLayer().GetConnection("udp", addr.String()); err == nil {
			conn.TryClose() // release only our reference, not the listener
			return done, closeSocket, nil
		}
		select {
		case <-ctx.Done():
			closeSocket()
			<-done
			return nil, nil, ctx.Err()
		case <-timeout.C:
			closeSocket()
			<-done
			return nil, nil, errors.New("SIP listener startup timed out")
		case <-done:
			closeSocket()
			return nil, nil, errors.New("SIP listener stopped before ready")
		case <-poll.C:
		}
	}
}

func (s *station) reserve(c *call) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, until := range s.recent {
		if now.After(until) {
			delete(s.recent, id)
		}
	}
	if (s.active != nil && !s.active.finishing) || !s.recent[c.from+"|"+c.id].IsZero() {
		return false
	}
	s.recent[c.from+"|"+c.id] = now.Add(2 * time.Minute)
	// HA names files with whole-second timestamps. For two distinct calls in
	// the same second preserve the ring but omit the ambiguous second clip.
	c.when = now
	c.started = now.Unix()
	key := sha256.Sum256([]byte(c.id))
	s.lastCall = map[string]any{"id": fmt.Sprintf("%x", key[:16]), "from": c.from, "started_at": now}
	s.active = c
	s.clip = recording{}
	return true
}

func (s *station) invite(ctx context.Context, local, peer netip.Addr, from Contact, r *sip.Request, tx sip.ServerTransaction, dialogs *sipgo.DialogServerCache) {
	sock, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(local, 0)))
	if err != nil {
		reject(r, tx, 503, "Media unavailable")
		return
	}
	defer sock.Close()
	answer, f, err := answerSDP(r.Body(), local, sock.LocalAddr().(*net.UDPAddr).Port, uint64(time.Now().UnixNano()))
	if err != nil {
		reject(r, tx, 488, "Unsupported media offer")
		return
	}
	c := &call{id: r.CallID().Value(), from: from.SIP}
	if !s.reserve(c) {
		reject(r, tx, 486, "Busy Here")
		return
	}
	c.trace("received")
	var result chan recording
	var keepTail bool
	defer func() {
		s.mu.Lock()
		c.finishing = true
		c.dialog = nil
		s.mu.Unlock()
		if !keepTail || result == nil || ctx.Err() != nil || sock.SetReadDeadline(time.Now().Add(mediaTail)) != nil {
			sock.Close()
		}
		var clip recording
		if result != nil {
			clip = <-result
		}
		s.mu.Lock()
		// A new call can already own a different receive socket and playback slot.
		if s.active == c {
			if c.started > s.lastStamp {
				s.lastStamp = c.started
				clip.callID = c.id
				clip.station = c.from
				s.clip = clip
			}
			s.active = nil
		}
		s.mu.Unlock()
		if s.archive != nil {
			if err := s.archive.save(c, clip); err != nil {
				log.Printf("archive save failed: %v", err)
			}
		}
		c.trace(fmt.Sprintf("ended raw=%d mp4=%d", len(clip.raw), len(clip.mp4)))
	}()
	if err = tx.Respond(sip.NewResponseFromRequest(r, 100, "Trying", nil)); err != nil {
		return
	}
	d, err := dialogs.ReadInvite(r, tx)
	if err != nil {
		reject(r, tx, 400, "Invalid dialog")
		return
	}
	defer d.Close()
	if f != nil {
		result = make(chan recording, 1)
		go func() { result <- receiveVideo(sock, peer, f) }()
	}
	// The DNAKE host sends this provisional response before the SDP answer.
	if err = d.Respond(101, "Dialog Establishement", nil); err != nil {
		return
	}
	if err = d.Respond(180, "Ringing", answer, sip.NewHeader("Content-Type", "application/sdp")); err != nil {
		return
	}
	go s.notify(ctx, c)
	// Bound outstanding INVITE retransmissions when a station disappears before ACK.
	guard := time.AfterFunc(32*time.Second, tx.Terminate)
	err = d.RespondSDP(answer)
	guard.Stop()
	if err != nil || d.LoadState() != sip.DialogStateConfirmed {
		return
	}
	s.mu.Lock()
	c.dialog = d
	s.mu.Unlock()
	if s.controlReady() && s.cfg.Auto != nil {
		actions, stopActions := context.WithCancel(d.Context())
		defer stopActions()
		go s.autoActions(actions, c, d)
	}
	timer := time.NewTimer(35 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-d.Context().Done():
		keepTail = true
	case <-timer.C:
		if err := c.hangup(ctx, d); err != nil {
			log.Print("SIP call timed out")
		} else {
			keepTail = true
		}
	}
}

func (c *call) hangup(ctx context.Context, d *sipgo.DialogServerSession) error {
	if d == nil {
		return errors.New("call has not been acknowledged")
	}
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c.byeOnce.Do(func() { c.byeErr = d.Bye(wait) })
	if err := c.byeErr; err != nil {
		return fmt.Errorf("SIP hangup: %w", err)
	}
	return nil
}
