package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

type station struct {
	cfg         Config
	discovery   discoveryStatus
	native      nativeControl
	mu          sync.Mutex
	active      *call
	clip        recording
	lastStamp   int64
	lastCall    map[string]any
	recent      map[string]time.Time
	token       string
	accessToken string
	archive     *archiveStore
	client      *http.Client
}

func newStation(c Config) (*station, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	c.Device.Stream = "h264"
	c.Device.Playback = "/playback"
	s := &station{cfg: c, recent: make(map[string]time.Time), client: &http.Client{
		Timeout: 4 * time.Second, Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	if c.TokenFile != "" {
		b, err := os.ReadFile(c.TokenFile)
		if err != nil {
			return nil, err
		}
		s.token = strings.TrimSpace(string(b))
		if s.token == "" {
			return nil, errors.New("empty HA token")
		}
	}
	if c.AccessTokenFile != "" {
		b, err := os.ReadFile(c.AccessTokenFile)
		if err != nil {
			return nil, err
		}
		s.accessToken = strings.TrimSpace(string(b))
		if len(s.accessToken) < 32 || strings.ContainsAny(s.accessToken, " \r\n\t") {
			return nil, errors.New("access token must contain at least 32 characters without whitespace")
		}
	}
	return s, nil
}

func (s *station) notify(ctx context.Context, c *call) {
	if s.cfg.Callback == "" {
		return
	}
	form := url.Values{"event": {"ring"}, "from": {c.from}, "to": {s.cfg.Device.SIP}, "call_id": {c.id}}
	req, err := http.NewRequestWithContext(ctx, "POST", s.cfg.Callback, strings.NewReader(form.Encode()))
	if err != nil {
		log.Print("callback request invalid")
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		c.trace("callback_request_error")
		log.Printf("HA callback failed: %v", err)
		return
	}
	defer resp.Body.Close()
	c.trace(fmt.Sprintf("callback_http %d", resp.StatusCode))
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode/100 != 2 {
		log.Printf("HA callback HTTP %d", resp.StatusCode)
	}
}
