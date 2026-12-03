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

func TestVisitorUnlockUsesCallingEntranceAndResidencePermit(t *testing.T) {
	for _, tc := range []struct {
		name, entry, failAt                 string
		manual, disabled, silent, cancelled bool
		want                                string
		wantError                           bool
	}{
		{name: "first_floor", entry: "1F", want: "1F:unlock,1F:permit"},
		{name: "basement_one", entry: "B1", want: "B1:unlock,B1:permit"},
		{name: "basement_two", entry: "B2", want: "B2:unlock,B2:permit"},
		{name: "ha_manual_unlock", entry: "B1", manual: true, want: "B1:unlock,B1:permit"},
		{name: "linkage_disabled", entry: "B1", disabled: true, want: "B1:unlock"},
		{name: "unlock_rejected", entry: "B1", failAt: "unlock", want: "B1:unlock", wantError: true},
		{name: "permit_rejected", entry: "B1", failAt: "permit", want: "B1:unlock,B1:permit", wantError: true},
		{name: "permit_timeout_no_second_unlock", entry: "B1", failAt: "permit", silent: true, want: "B1:unlock,B1:permit", wantError: true},
		{name: "cancelled_before_unlock", entry: "B1", cancelled: true, wantError: true},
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
			holder := listen(2)
			local := holder.LocalAddr().String()
			holder.Close()
			cfg := Config{
				Listen: netip.MustParseAddrPort("127.0.0.1:18080"), HA: netip.MustParseAddr("127.0.0.1"),
				Callback: "http://127.0.0.1:18081/api/doorlink/lab", Floor: "6",
				Device: Device{SIP: "resident@" + local, Brand: "dnake", Protocol: "3", Family: "1"},
				Dnake:  &DnakeConfig{Build: 1, Unit: 2, Elevator: 0},
				Auto:   &AutoActions{UnlockSeconds: 5, HangupSeconds: 3, Elevator: !tc.disabled},
			}
			var mu sync.Mutex
			var events []string
			seen := map[string]bool{}
			var readers sync.WaitGroup
			var doors []*net.UDPConn
			entries := map[string]string{}
			for i, name := range []string{"1F", "B1", "B2"} {
				door := listen(byte(i + 3))
				doors = append(doors, door)
				entry := name + "@" + door.LocalAddr().String()
				entries[name] = entry
				cfg.Device.Stations = append(cfg.Device.Stations, Contact{SIP: entry})
				readers.Add(1)
				go func() {
					defer readers.Done()
					buffer := make([]byte, 8192)
					for {
						n, peer, err := door.ReadFromUDPAddrPort(buffer)
						if err != nil {
							return
						}
						msg, err := sip.ParseMessage(buffer[:n])
						if err != nil {
							t.Errorf("SIP parse: %v", err)
							continue
						}
						req, ok := msg.(*sip.Request)
						if !ok || req.Method != sip.MESSAGE {
							t.Error("unexpected message")
							continue
						}
						var p dnakeParams
						if err := xml.Unmarshal(req.Body(), &p); err != nil {
							t.Error(err)
						}
						kind := p.Event
						if p.URL == "/elev/join" {
							kind = "join"
						}
						if p.Event != "unlock" && p.Event != "permit" {
							t.Errorf("unexpected visitor command %s", p.URL)
						}
						if p.Direction != nil {
							t.Error("visitor linkage sent a direction command")
						}
						if p.Floor == nil || *p.Floor != 6 || p.Build == nil || *p.Build != 1 || p.Unit == nil || *p.Unit != 2 || p.Family == nil || *p.Family != 1 {
							t.Error("visitor entry replaced the authorized residence floor/household")
						}
						if p.Event == "permit" && p.To != "sip:"+entry {
							t.Error("permit XML points to another entrance")
						}
						if req.Recipient.User != name || peer.String() != local {
							t.Error("unexpected SIP target/source")
						}
						mu.Lock()
						id := req.CallID().Value()
						if !seen[id] {
							events = append(events, name+":"+kind)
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
						response := sip.NewResponseFromRequest(req, code, "Result", []byte("<params><resultCode>0</resultCode></params>"))
						if _, err := door.WriteToUDPAddrPort([]byte(response.String()), peer); err != nil {
							t.Error(err)
						}
					}
				}()
			}
			defer func() {
				for _, door := range doors {
					door.Close()
				}
				readers.Wait()
			}()
			cfg.Dnake.Station = entries["1F"]
			s, err := newStation(cfg)
			if err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			done, closeSIP, err := s.sipServer(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { closeSIP(); <-done }()
			commandCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			if tc.cancelled {
				cancel()
			}
			if tc.manual {
				form := url.Values{"event": {"unlock"}, "from": {cfg.Device.SIP}, "family": {"1"}, "to": {entries[tc.entry]}}
				r := httptest.NewRequest("POST", "/", strings.NewReader(form.Encode())).WithContext(commandCtx)
				r.RemoteAddr = "127.0.0.1:45000"
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				w := httptest.NewRecorder()
				s.ServeHTTP(w, r)
				if w.Code != 200 {
					t.Errorf("manual unlock: %d %s", w.Code, w.Body.String())
				}
			} else if err := s.nativeCommand(commandCtx, "unlock", entries[tc.entry]); (err != nil) != tc.wantError {
				t.Errorf("control error %v, wantError=%v", err, tc.wantError)
			}
			mu.Lock()
			got := strings.Join(events, ",")
			mu.Unlock()
			if got != tc.want {
				t.Errorf("commands %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDnakeResultCodeRecordsOnlyNumericMetadata(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"", "absent"},
		{"<params/>", "absent"},
		{"<params><resultCode>0</resultCode></params>", "0"},
		{"<params><resultCode>-7</resultCode></params>", "-7"},
		{"<params><resultCode>private reply text</resultCode></params>", "unparsed"},
		{"<params><resultCode>0", "unparsed"},
		{strings.Repeat("x", 8193), "unparsed"},
	} {
		if got := dnakeResultCode([]byte(tc.body)); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}
