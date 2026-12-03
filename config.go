package main

import (
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

type Contact struct {
	Name string `json:"name,omitempty"`
	SIP  string `json:"sip"`
	RTSP string `json:"rtsp_url,omitempty"`
}

type Device struct {
	SIP      string    `json:"sip"`
	Family   string    `json:"family"`
	Stations []Contact `json:"stations"`
	Brand    string    `json:"brand"`
	Protocol string    `json:"protocol"`
	Stream   string    `json:"stream"`
	Playback string    `json:"playback"`
}

// Identity accepts the same user@IPv4:port form as the existing integration.
func identity(value string) (string, netip.AddrPort, error) {
	user, host, ok := strings.Cut(value, "@")
	addr, err := netip.ParseAddrPort(host)
	if !ok || user == "" || err != nil || !addr.Addr().Is4() || addr.Addr().IsUnspecified() || addr.Port() == 0 {
		return "", netip.AddrPort{}, errors.New("invalid SIP contact")
	}
	return user, addr, nil
}

type Config struct {
	AccessTokenFile string         `json:"access_token_file,omitempty"`
	DataDir         string         `json:"data_dir,omitempty"`
	KeepRecordings  int            `json:"keep_recordings,omitempty"`
	Dnake           *DnakeConfig   `json:"dnake_control,omitempty"`
	Device          Device         `json:"device"`
	Listen          netip.AddrPort `json:"http_listen"`
	HA              netip.Addr     `json:"ha_peer"`
	Callback        string         `json:"callback_url"`
	TokenFile       string         `json:"token_file"`
	Floor           string         `json:"floor"`
	Auto            *AutoActions   `json:"auto,omitempty"`
}

type AutoActions struct {
	UnlockSeconds int  `json:"unlock_after_seconds"`
	HangupSeconds int  `json:"hangup_after_unlock_seconds"`
	Elevator      bool `json:"elevator_after_unlock"`
}

var callbackPath = regexp.MustCompile(`^/api/doorlink/[A-Za-z0-9_-]+$`)

func (c Config) validate() error {
	_, me, err := identity(c.Device.SIP)
	if err != nil || c.Device.Brand != "dnake" || c.Device.Protocol != "3" || c.Device.Family == "" || c.Floor == "" {
		return errors.New("expected DNAKE V3 monitor, family and floor")
	}
	if !c.Listen.IsValid() || !c.Listen.Addr().Is4() || c.Listen.Addr().IsUnspecified() || c.Listen.Port() == 0 {
		return errors.New("explicit IPv4 HTTP listener required")
	}
	if c.Listen.Addr() == me.Addr() && !me.Addr().IsLoopback() {
		return errors.New("HTTP must bind to the home network, not the door network")
	}
	if c.KeepRecordings < 0 || c.KeepRecordings > 1000 {
		return errors.New("keep_recordings must be 0 (default 50) through 1000")
	}
	if c.Callback == "" && (c.AccessTokenFile == "" || c.HA.IsValid() || c.TokenFile != "") {
		return errors.New("standalone mode requires access_token_file; omit all HA callback settings")
	}
	if c.Dnake != nil {
		if !validResidentNumber(c.Floor) || !validResidentNumber(c.Device.Family) || c.Dnake.Build < 0 || c.Dnake.Unit < 0 || c.Dnake.Build > 999 || c.Dnake.Unit > 999 || c.Dnake.Elevator < 0 || c.Dnake.Elevator > 99 {
			return errors.New("invalid native control settings")
		}
		found := false
		for _, station := range c.Device.Stations {
			found = found || station.SIP == c.Dnake.Station
		}
		if !found {
			return errors.New("elevator station is not a configured door station")
		}
	}

	if len(c.Device.Stations) == 0 {
		return errors.New("station list is empty")
	}
	seen := map[netip.Addr]bool{}
	for _, s := range c.Device.Stations {
		_, addr, err := identity(s.SIP)
		if err != nil || addr.Addr() == me.Addr() || seen[addr.Addr()] {
			return errors.New("invalid or duplicate station")
		}
		seen[addr.Addr()] = true
	}
	if c.Callback != "" {
		if !c.HA.Is4() || c.HA.IsUnspecified() {
			return errors.New("explicit HA peer required for callback")
		}
		u, err := url.Parse(c.Callback)
		if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !callbackPath.MatchString(u.Path) || u.Hostname() != c.HA.String() || (u.Scheme != "https" && !(u.Scheme == "http" && c.HA.IsLoopback())) {
			return errors.New("callback must use the fixed HA peer, HTTPS and its integration path")
		}
		if u.Scheme == "https" && c.TokenFile == "" {
			return errors.New("HA bearer token file required")
		}
	}
	if c.Auto != nil && c.Dnake == nil {
		return errors.New("automatic actions require native DNAKE control")
	}
	if c.Auto != nil && (c.Auto.UnlockSeconds < 1 || c.Auto.UnlockSeconds > 9 || c.Auto.HangupSeconds < 1 || c.Auto.HangupSeconds > 9) {
		return errors.New("automatic action delays must be 1–9 seconds")
	}

	return nil
}
