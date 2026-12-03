package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
)

func TestConfigRejectsRetiredCenterSettings(t *testing.T) {
	base, err := os.ReadFile("station.lab.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"sip_center", "registration", "dnake_presence"} {
		t.Run(key, func(t *testing.T) {
			var cfg map[string]any
			if err := json.Unmarshal(base, &cfg); err != nil {
				t.Fatal(err)
			}
			cfg[key] = nil
			data, _ := json.Marshal(cfg)
			path := filepath.Join(t.TempDir(), "station.json")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			if err := run(context.Background(), path, true); err == nil || !strings.Contains(err.Error(), "unknown field") {
				t.Fatalf("retired setting accepted: %v", err)
			}
		})
	}
}

func TestShutdownDrainsAcceptedElevatorRequest(t *testing.T) {
	listen := func(ip byte) *net.UDPConn {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, ip)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	door, holder := listen(3), listen(2)
	resident := "resident@" + holder.LocalAddr().String()
	holder.Close()
	httpPort, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := httpPort.Addr().String()
	httpPort.Close()
	entry := "entrance@" + door.LocalAddr().String()
	cfg := Config{Listen: netip.MustParseAddrPort(address), HA: netip.MustParseAddr("127.0.0.1"), Callback: "http://127.0.0.1:18081/api/doorlink/lab", Floor: "6",
		Device: Device{SIP: resident, Brand: "dnake", Protocol: "3", Family: "1", Stations: []Contact{{SIP: entry}}},
		Dnake:  &DnakeConfig{Station: entry, Build: 1, Unit: 2, Elevator: 0}}
	data, _ := json.Marshal(cfg)
	path := filepath.Join(t.TempDir(), "station.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	permitSeen, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	events := make(chan string, 10)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		buf := make([]byte, 8192)
		for {
			n, peer, err := door.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			message, err := sip.ParseMessage(buf[:n])
			if err != nil {
				t.Error(err)
				return
			}
			req := message.(*sip.Request)
			var params dnakeParams
			if err := xml.Unmarshal(req.Body(), &params); err != nil {
				t.Error(err)
				return
			}
			kind := strings.TrimPrefix(params.URL, "/elev/")
			events <- kind
			if kind == "permit" {
				close(permitSeen)
				<-release
			}
			response := sip.NewResponseFromRequest(req, 200, "OK", nil)
			door.WriteToUDPAddrPort([]byte(response.String()), peer)
		}
	}()
	defer func() { unblock(); door.Close(); <-readerDone }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, path, false) }()
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	deadline := time.Now().Add(time.Second)
	for {
		response, err := client.Get("http://" + address + "/status")
		if err == nil {
			response.Body.Close()
			if response.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("HTTP listener not ready")
		}
		time.Sleep(time.Millisecond)
	}
	result := make(chan int, 1)
	go func() {
		response, err := client.PostForm("http://"+address+"/", url.Values{"from": {resident}, "family": {"1"}, "event": {"appoint"}, "direct": {"2"}})
		if err != nil {
			result <- 0
			return
		}
		response.Body.Close()
		result <- response.StatusCode
	}()
	select {
	case <-permitSeen:
	case <-time.After(time.Second):
		t.Fatal("request did not reach permit")
	}
	cancel()
	select {
	case err := <-done:
		t.Fatalf("service stopped with an accepted request in progress: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	unblock()
	if code := <-result; code != 200 {
		t.Fatalf("accepted request interrupted: HTTP %d", code)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	// run allows five seconds for HTTP shutdown; Shutdown also polls active
	// connections with backoff. A one-second assertion races that polling.
	case <-time.After(6 * time.Second):
		t.Fatal("service did not stop after draining")
	}
	for _, want := range []string{"permit", "join", "appoint"} {
		if got := <-events; got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	}
}
