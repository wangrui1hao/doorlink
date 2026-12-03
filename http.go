package main

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

func sendJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *station) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if s.accessToken != "" && s.serveWeb(w, r) {
		return
	}
	addr, err := netip.ParseAddrPort(r.RemoteAddr)
	if s.accessToken != "" {
		given := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.Header.Get("Authorization") != "Bearer "+given || subtle.ConstantTimeCompare([]byte(given), []byte(s.accessToken)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "access token required", 401)
			return
		}
	} else if err != nil || !s.cfg.HA.IsValid() || addr.Addr().Unmap() != s.cfg.HA {
		http.Error(w, "HA peer required", 403)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case r.Method == "POST" && r.URL.Path == "/control":
		var command struct {
			Event   string `json:"event"`
			Station string `json:"station,omitempty"`
			CallID  string `json:"call_id,omitempty"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if decoder.Decode(&command) != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid command JSON", 400)
			return
		}
		if command.Event != "unlock" && command.Event != "appoint" && command.Event != "bye" {
			http.Error(w, "unsupported command", 400)
			return
		}
		r.PostForm = url.Values{"event": {command.Event}, "from": {s.cfg.Device.SIP}, "family": {s.cfg.Device.Family}, "direct": {"2"}, "to": {command.Station}, "call_id": {command.CallID}}
		s.command(w, r)
	case r.Method == "GET" && r.URL.Path == "/recordings":
		if s.archive == nil {
			sendJSON(w, []archiveEntry{})
			return
		}
		sendJSON(w, s.archive.list())
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/recordings/"):
		if s.archive == nil {
			http.NotFound(w, r)
			return
		}
		s.archive.serve(w, r)
	case r.Method == "GET" && r.URL.Path == "/config":
		sendJSON(w, s.cfg.Device)
	case r.Method == "GET" && r.URL.Path == "/status":
		status := map[string]any{"online": true, "control_backend_configured": s.controlReady()}
		s.mu.Lock()
		status["discovery"] = s.discovery
		status["last_call"] = s.lastCall
		status["active_call"] = nil
		if s.active != nil && !s.active.finishing {
			status["active_call"] = map[string]any{"call_id": s.active.id, "from": s.active.from, "started_at": s.active.when}
		}
		s.mu.Unlock()
		status["automatic_unlock"] = s.cfg.Auto != nil
		status["recording_enabled"] = s.archive != nil
		sendJSON(w, status)
	case r.Method == "GET" && (r.URL.Path == "/playback" || r.URL.Path == "/playback/info" || r.URL.Path == "/playback/mp4" || r.URL.Path == "/playback/mp4/info"):
		s.mu.Lock()
		clip, stamp := s.clip, s.lastStamp
		s.mu.Unlock()
		data, ext, contentType := clip.raw, ".h264", "video/h264"
		if strings.HasPrefix(r.URL.Path, "/playback/mp4") {
			data, ext, contentType = clip.mp4, ".mp4", "video/mp4"
		}
		if len(data) == 0 {
			http.Error(w, "no completed clip", 404)
			return
		}
		name := strconv.FormatInt(stamp, 10) + ext
		if strings.HasSuffix(r.URL.Path, "/info") {
			sendJSON(w, map[string]any{"filename": name, "size": len(data), "mp4_size": len(clip.mp4), "frames": clip.frames, "call_id": clip.callID, "from": clip.station})
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = io.Copy(w, bytes.NewReader(data))
	case r.Method == "POST" && r.URL.Path == "/":
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "invalid form", 400)
			return
		}
		s.command(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *station) command(w http.ResponseWriter, r *http.Request) {
	// Use only body fields. The production integration posts URL-encoded forms.
	form := r.PostForm
	event := form.Get("event")
	if event == "doorlink" {
		if s.cfg.Callback == "" {
			http.Error(w, "callback is disabled", 400)
			return
		}
		var data struct {
			API string `json:"api"`
		}
		dest, _ := url.Parse(s.cfg.Callback)
		if json.Unmarshal([]byte(form.Get("data")), &data) != nil || data.API != dest.Path {
			http.Error(w, "callback entry mismatch", 400)
			return
		}
		sendJSON(w, map[string]bool{"ok": true})
		return
	}
	if event == "bye" {
		s.mu.Lock()
		c := s.active
		if c == nil || c.dialog == nil || (form.Get("call_id") != "" && form.Get("call_id") != c.id) || (form.Get("to") != "" && form.Get("to") != s.cfg.Device.SIP && form.Get("to") != c.from) {
			s.mu.Unlock()
			http.Error(w, "no matching call", 409)
			return
		}
		dialog := c.dialog
		s.mu.Unlock()
		if err := c.hangup(r.Context(), dialog); err != nil {
			http.Error(w, "hangup failed", 502)
			return
		}
		sendJSON(w, map[string]bool{"ok": true})
		return
	}
	values, err := s.controlForm(form)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if !s.controlReady() {
		http.Error(w, "native control not configured", 503)
		return
	}
	if err := s.nativeManual(r.Context(), values); err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	sendJSON(w, map[string]bool{"accepted": true})
}

func (s *station) controlForm(f url.Values) (url.Values, error) {
	invalid := errors.New("unsupported household control")
	if f.Get("from") != s.cfg.Device.SIP || f.Get("family") != s.cfg.Device.Family {
		return nil, invalid
	}
	event, target := f.Get("event"), f.Get("to")
	out := url.Values{"event": {event}, "from": {s.cfg.Device.SIP}, "family": {s.cfg.Device.Family}, "to": {target}, "direct": {"1"}}
	switch event {
	case "unlock":
		for _, c := range s.cfg.Device.Stations {
			if c.SIP == target {
				return out, nil
			}
		}
		return nil, invalid
	case "appoint", "permit":
		if target != "" && target != s.cfg.Device.SIP {
			return nil, invalid
		}
		if floor := f.Get("floor"); floor != "" && floor != s.cfg.Floor {
			return nil, invalid
		}
		if event == "appoint" {
			if f.Get("direct") != "2" {
				return nil, invalid
			}
			out.Set("direct", "2")
		}
		out.Set("floor", s.cfg.Floor)
		return out, nil
	default:
		return nil, invalid
	}
}
