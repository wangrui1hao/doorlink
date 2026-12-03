package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func standalone(t *testing.T) (*station, string) {
	t.Helper()
	token := strings.Repeat("test-only-", 8)
	path := filepath.Join(t.TempDir(), "access.token")
	if err := os.WriteFile(path, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Listen: netip.MustParseAddrPort("127.0.0.1:18080"), AccessTokenFile: path, Floor: "6", Device: Device{SIP: "resident@127.0.0.2:15060", Family: "2", Brand: "dnake", Protocol: "3", Stations: []Contact{{SIP: "entrance@127.0.0.3:15061"}}}}
	s, err := newStation(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s, token
}

func TestStandaloneAuthenticationAndScope(t *testing.T) {
	s, token := standalone(t)
	request := func(method, path, auth, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:4444"
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/status", "/config", "/recordings", "/playback/mp4", "/recordings/../config/access.token"} {
		for _, auth := range []string{"", "Bearer wrong", token, "Basic " + token} {
			if w := request("GET", path, auth, ""); w.Code != 401 {
				t.Fatalf("%s: %d", path, w.Code)
			}
		}
	}
	if w := request("GET", "/", "", ""); w.Code != 200 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal("login shell unavailable or unprotected")
	}
	if w := request("GET", "/status", "Bearer "+token, ""); w.Code != 200 || strings.Contains(w.Body.String(), token) {
		t.Fatal("bad authenticated status")
	}
	for _, body := range []string{`{"event":"unlock","station":"intruder@127.0.0.9:5060"}`, `{"event":"appoint","floor":"999"}`, `{"event":"unlock"} {}`, `{"event":"permit"}`} {
		if w := request("POST", "/control", "Bearer "+token, body); w.Code != 400 {
			t.Fatalf("scope check: %d %s", w.Code, w.Body.String())
		}
	}
	if w := request("POST", "/control", "Bearer "+token, `{"event":"appoint"}`); w.Code != 503 {
		t.Fatal("unconfigured control did not fail closed")
	}
	s.notify(context.Background(), &call{}) // No callback required in standalone mode.
	bad := s.cfg
	bad.AccessTokenFile = ""
	if bad.validate() == nil {
		t.Fatal("unauthenticated standalone accepted")
	}
	bad = s.cfg
	bad.Listen = netip.MustParseAddrPort("198.51.100.20:18080")
	bad.Device.SIP = "resident@198.51.100.20:5060"
	if bad.validate() == nil {
		t.Fatal("web listener on door network accepted")
	}
	bad = s.cfg
	bad.TokenFile = "orphan.token"
	if bad.validate() == nil {
		t.Fatal("partial callback config accepted")
	}
}

func TestArchiveRetentionRestartAndRange(t *testing.T) {
	dir := t.TempDir()
	a, err := openArchive(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		c := &call{id: string(rune('a' + i)), from: "entrance@127.0.0.3:5060", when: time.Unix(100+int64(i), 0)}
		if err := a.save(c, recording{mp4: []byte("0123456789"), frames: 1}); err != nil {
			t.Fatal(err)
		}
	}
	a, err = openArchive(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	entries := a.list()
	if len(entries) != 2 || entries[0].StartedAt.Unix() != 102 {
		t.Fatal(entries)
	}
	items, _ := os.ReadDir(dir)
	if len(items) != 2 {
		t.Fatal("retention did not delete old files")
	}
	r := httptest.NewRequest("GET", "/recordings/"+entries[0].ID, nil)
	r.Header.Set("Range", "bytes=2-5")
	w := httptest.NewRecorder()
	a.serve(w, r)
	if w.Code != 206 || w.Body.String() != "2345" {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, path := range []string{"../access.token", entries[0].ID + "/../meta.json", strings.Repeat("0", 20) + "-" + strings.Repeat("f", 16)} {
		w := httptest.NewRecorder()
		a.serve(w, httptest.NewRequest("GET", "/recordings/"+path, nil))
		if w.Code != 404 {
			t.Fatal(path, w.Code)
		}
	}
	c := &call{id: "no-video", from: "entrance", when: time.Unix(103, 0)}
	if err := a.save(c, recording{}); err != nil {
		t.Fatal(err)
	}
	if a.list()[0].Video {
		t.Fatal("missing video reported as available")
	}
	if len(a.list()) != 2 {
		t.Fatal("retention changed")
	}
}

func TestConfigurationRejectsTrailingJSON(t *testing.T) {
	s, _ := standalone(t)
	b, _ := json.Marshal(s.cfg)
	path := filepath.Join(t.TempDir(), "station.json")
	if err := os.WriteFile(path, bytes.Join([][]byte{b, []byte("{}")}, nil), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), path, true); err == nil {
		t.Fatal("multiple config objects accepted")
	}
}
