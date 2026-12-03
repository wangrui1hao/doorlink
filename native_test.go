package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"net"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/emiago/sipgo/sip"
)

func TestNativeResidentCommands(t *testing.T) {
	listen := func(ip byte) *net.UDPConn {
		p, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, ip)})
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { p.Close() })
		return p
	}
	door := listen(3)
	holder := listen(2)
	addr := holder.LocalAddr().(*net.UDPAddr).AddrPort()
	holder.Close()
	stationIP := door.LocalAddr().(*net.UDPAddr).AddrPort()
	entry := "entrance@" + stationIP.String()
	cfg := Config{Listen: netip.MustParseAddrPort("127.0.0.1:18080"), HA: netip.MustParseAddr("127.0.0.1"), Callback: "http://127.0.0.1:18081/api/doorlink/lab", Floor: "6",
		Device: Device{SIP: "resident@" + addr.String(), Brand: "dnake", Protocol: "3", Family: "1", Stations: []Contact{{SIP: entry}}},
		Dnake:  &DnakeConfig{Station: entry, Build: 1, Unit: 2, Elevator: 0}, Auto: &AutoActions{UnlockSeconds: 5, HangupSeconds: 3, Elevator: true}}
	s, e := newStation(cfg)
	if e != nil {
		t.Fatal(e)
	}
	var mu sync.Mutex
	var events []string
	failPermit := false
	errors := make(chan string, 10)
	reply := func(p *net.UDPConn, source netip.AddrPort, req *sip.Request, code int, headers ...sip.Header) {
		r := sip.NewResponseFromRequest(req, code, "Result", nil)
		for _, h := range headers {
			r.AppendHeader(h)
		}
		if _, e := p.WriteToUDPAddrPort([]byte(r.String()), source); e != nil {
			errors <- "response write"
		}
	}
	parse := func(p *net.UDPConn) (*sip.Request, netip.AddrPort, error) {
		b := make([]byte, 8192)
		n, source, e := p.ReadFromUDPAddrPort(b)
		if e != nil {
			return nil, source, e
		}
		msg, e := sip.ParseMessage(b[:n])
		if e != nil {
			return nil, source, e
		}
		req, ok := msg.(*sip.Request)
		if !ok {
			return nil, source, os.ErrInvalid
		}
		return req, source, nil
	}
	go func() {
		for {
			req, source, e := parse(door)
			if e != nil {
				return
			}
			if req.Method != sip.MESSAGE || source != addr || req.ContentType() == nil || req.ContentType().Value() != "text/plain" {
				errors <- "bad control envelope"
			}
			var p dnakeParams
			if xml.Unmarshal(req.Body(), &p) != nil {
				errors <- "bad XML"
			}
			kind := p.Event
			if p.URL == "/elev/join" {
				kind = "join"
			}
			if kind != "join" && (p.Build == nil || *p.Build != 1 || p.Unit == nil || *p.Unit != 2 || p.Floor == nil || *p.Floor != 6 || p.Family == nil || *p.Family != 1) {
				errors <- "wrong household scope"
			}
			if kind == "unlock" && (p.Host != "resident" || p.Index == nil || *p.Index != 0) {
				errors <- "wrong unlock scope"
			}
			if kind == "appoint" {
				kind += "-" + strconv.Itoa(*p.Direction)
			}
			mu.Lock()
			events = append(events, kind)
			fail := failPermit && p.Event == "permit"
			mu.Unlock()
			code := 200
			if fail {
				code = 403
			}
			reply(door, source, req, code)
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done, closeSIP, e := s.sipServer(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { closeSIP(); <-done }()
	invoke := func(event string) int {
		f := url.Values{"event": {event}, "from": {cfg.Device.SIP}, "family": {"1"}, "direct": {"2"}}
		if event == "unlock" {
			f.Set("to", entry)
		}
		r := httptest.NewRequest("POST", "/", strings.NewReader(f.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = "127.0.0.1:45454"
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w.Code
	}
	for _, extra := range []url.Values{
		{"event": {"unlock"}, "to": {"unknown@127.0.0.9:5060"}},
		{"event": {"appoint"}, "floor": {"18"}, "direct": {"2"}},
		{"event": {"permit"}, "family": {"9"}},
	} {
		form := url.Values{"from": {cfg.Device.SIP}, "family": {"1"}}
		for k, v := range extra {
			form[k] = v
		}
		r := httptest.NewRequest("POST", "/", strings.NewReader(form.Encode()))
		r.RemoteAddr = "127.0.0.1:45000"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Fatalf("out-of-scope control accepted: %d", w.Code)
		}
	}
	for _, ev := range []string{"unlock", "appoint", "permit"} {
		if code := invoke(ev); code != 200 {
			t.Fatalf("%s -> %d", ev, code)
		}
	}
	mu.Lock()
	observed := strings.Join(events, ",")
	events = nil
	failPermit = true
	mu.Unlock()
	want := "unlock,permit,permit,join,appoint-2,permit"
	if observed != want {
		t.Fatalf("actions %s", observed)
	}
	if invoke("unlock") != 502 {
		t.Fatal("partial operation must fail")
	}
	mu.Lock()
	observed = strings.Join(events, ",")
	mu.Unlock()
	if observed != "unlock,permit" {
		t.Fatal("continued after floor permit failed", observed)
	}
	select {
	case msg := <-errors:
		t.Fatal(msg)
	default:
	}
	r := httptest.NewRequest("GET", "/status", nil)
	r.RemoteAddr = "127.0.0.1:45454"
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	var status map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status["online"] != true || status["control_backend_configured"] != true || status["discovery"] == nil {
		t.Fatalf("unexpected local status: %v", status)
	}
}
