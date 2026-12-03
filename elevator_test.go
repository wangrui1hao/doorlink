package main

import (
	"context"
	"encoding/xml"
	"net"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/emiago/sipgo/sip"
)

func TestElevatorCallPermitsFloorBeforeCalling(t *testing.T) {
	for _, tc := range []struct {
		name       string
		failAt     string
		silent     bool
		wrongFloor bool
		toResident bool
		cancelled  bool
		wantCode   int
		wantEvents string
		wantError  string
	}{
		{name: "success", wantCode: 200, wantEvents: "permit,join,appoint"},
		{name: "ha_button_and_lock_automation", toResident: true, wantCode: 200, wantEvents: "permit,join,appoint"},
		{name: "permit_rejected", failAt: "permit", wantCode: 502, wantEvents: "permit", wantError: "permit rejected"},
		{name: "permit_unconfirmed", failAt: "permit", silent: true, wantCode: 502, wantEvents: "permit", wantError: "permit result unknown"},
		{name: "join_rejected", failAt: "join", wantCode: 502, wantEvents: "permit,join", wantError: "floor permit accepted, elevator join failed"},
		{name: "appoint_rejected", failAt: "appoint", wantCode: 502, wantEvents: "permit,join,appoint", wantError: "floor permit accepted, elevator appointment failed"},
		{name: "wrong_floor", wrongFloor: true, wantCode: 400},
		{name: "cancelled_before_sending", cancelled: true, wantCode: 502, wantError: "context canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listen := func(ip byte) *net.UDPConn {
				conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, ip)})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { conn.Close() })
				return conn
			}
			door, holder := listen(3), listen(2)
			local := holder.LocalAddr().(*net.UDPAddr).AddrPort()
			holder.Close()
			entry := "entrance@" + door.LocalAddr().String()
			cfg := Config{
				Listen: netip.MustParseAddrPort("127.0.0.1:18080"), HA: netip.MustParseAddr("127.0.0.1"),
				Callback: "http://127.0.0.1:18081/api/doorlink/lab", Floor: "6",
				Device: Device{SIP: "resident@" + local.String(), Brand: "dnake", Protocol: "3", Family: "1", Stations: []Contact{{SIP: entry}}},
				Dnake:  &DnakeConfig{Station: entry, Build: 1, Unit: 2, Elevator: 0},
			}
			s, err := newStation(cfg)
			if err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			var events []string
			seen := make(map[string]bool)
			readerDone := make(chan struct{})
			go func() {
				defer close(readerDone)
				buffer := make([]byte, 8192)
				for {
					n, peer, err := door.ReadFromUDPAddrPort(buffer)
					if err != nil {
						return
					}
					msg, err := sip.ParseMessage(buffer[:n])
					if err != nil {
						t.Errorf("invalid SIP packet: %v", err)
						continue
					}
					req, ok := msg.(*sip.Request)
					if !ok || req.Method != sip.MESSAGE || peer != local {
						t.Error("unexpected control envelope")
						continue
					}
					var body dnakeParams
					if err := xml.Unmarshal(req.Body(), &body); err != nil {
						t.Errorf("invalid control XML: %v", err)
					}
					kind := strings.TrimPrefix(body.URL, "/elev/")
					if kind != "join" && (body.Floor == nil || *body.Floor != 6 || body.Family == nil || *body.Family != 1 || body.Build == nil || *body.Build != 1 || body.Unit == nil || *body.Unit != 2 || body.To != "sip:"+entry) {
						t.Error("command escaped the configured household/floor/target")
					}
					if kind == "appoint" && (body.Direction == nil || *body.Direction != 2) {
						t.Error("manual elevator direction changed")
					}
					// SIP may retransmit one unanswered transaction. Count logical
					// commands by Call-ID, so a retry of the whole flow is detected.
					id := req.CallID().Value()
					mu.Lock()
					if !seen[id] {
						events = append(events, kind)
						seen[id] = true
					}
					mu.Unlock()
					if kind == tc.failAt && tc.silent {
						continue
					}
					code := 200
					if kind == tc.failAt {
						code = 403
					}
					response := sip.NewResponseFromRequest(req, code, "Result", nil)
					if _, err := door.WriteToUDPAddrPort([]byte(response.String()), peer); err != nil {
						t.Errorf("reply failed: %v", err)
					}
				}
			}()
			defer func() { door.Close(); <-readerDone }()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done, closeSIP, err := s.sipServer(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { closeSIP(); <-done }()

			form := url.Values{"event": {"appoint"}, "from": {cfg.Device.SIP}, "family": {"1"}, "direct": {"2"}}
			if tc.toResident {
				form.Set("to", cfg.Device.SIP)
			}
			if tc.wrongFloor {
				form.Set("floor", "18")
			}
			req := httptest.NewRequest("POST", "/", strings.NewReader(form.Encode()))
			req.RemoteAddr = "127.0.0.1:45454"
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if tc.cancelled {
				cancelled, stop := context.WithCancel(context.Background())
				stop()
				req = req.WithContext(cancelled)
			}
			response := httptest.NewRecorder()
			s.ServeHTTP(response, req)
			if response.Code != tc.wantCode || !strings.Contains(response.Body.String(), tc.wantError) {
				t.Errorf("response %d %q, want %d containing %q", response.Code, response.Body.String(), tc.wantCode, tc.wantError)
			}
			mu.Lock()
			observed := strings.Join(events, ",")
			mu.Unlock()
			if observed != tc.wantEvents {
				t.Errorf("wire commands %q, want %q", observed, tc.wantEvents)
			}
		})
	}
}
