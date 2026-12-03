package main

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// Field names follow xswxm/home-assistant-dnake (MIT) and the installed V3 templates.
type DnakeConfig struct {
	Station  string `json:"station"`
	Build    int    `json:"build"`
	Unit     int    `json:"unit"`
	Elevator int    `json:"elevator"`
}
type nativeControl struct {
	mu     sync.Mutex
	client *sipgo.Client
}
type dnakeParams struct {
	XMLName   xml.Name `xml:"params"`
	App       string   `xml:"app,omitempty"`
	Event     string   `xml:"event,omitempty"`
	URL       string   `xml:"event_url"`
	Index     *int     `xml:"index,omitempty"`
	Host      string   `xml:"host,omitempty"`
	To        string   `xml:"to,omitempty"`
	Elevator  *int     `xml:"elev,omitempty"`
	Direction *int     `xml:"direct,omitempty"`
	Build     *int     `xml:"build,omitempty"`
	Unit      *int     `xml:"unit,omitempty"`
	Floor     *int     `xml:"floor,omitempty"`
	Family    *int     `xml:"family,omitempty"`
}

func (s *station) controlReady() bool { return s.cfg.Dnake != nil }
func (s *station) nativeCommand(ctx context.Context, event, target string) error {
	s.native.mu.Lock()
	defer s.native.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	// Target, household and floor checks apply before this serialized sequence.
	if s.native.client == nil {
		return errors.New("SIP transport is not ready")
	}
	if event == "unlock" {
		if err := s.dnakeMessage(ctx, "unlock", target, 0); err != nil {
			return err
		}
		if s.cfg.Auto != nil && s.cfg.Auto.Elevator {
			// Visitor pickup belongs to the calling entrance's door/elevator
			// linkage. Keep the residence floor in permit (not the entry floor).
			// The R1CL field baseline sends unlock + permit to that same peer;
			// an indoor appoint here instead calls at the residence's floor.
			if err := s.dnakeMessage(ctx, "permit", target, 0); err != nil {
				return fmt.Errorf("door accepted, floor permit failed: %w", err)
			}
		}
		return nil
	}
	if event == "appoint" {
		// Refresh this residence's floor access before every manual/HA call.
		if err := s.dnakeMessage(ctx, "permit", s.cfg.Dnake.Station, 0); err != nil {
			return err
		}
		if err := s.dnakeMessage(ctx, "join", s.cfg.Dnake.Station, 0); err != nil {
			return fmt.Errorf("floor permit accepted, elevator join failed: %w", err)
		}
		if err := s.dnakeMessage(ctx, "appoint", s.cfg.Dnake.Station, 2); err != nil {
			return fmt.Errorf("floor permit accepted, elevator appointment failed: %w", err)
		}
		return nil
	}
	if event == "permit" {
		return s.dnakeMessage(ctx, "permit", s.cfg.Dnake.Station, 0)
	}
	return errors.New("unsupported resident operation")
}
func (s *station) dnakeMessage(ctx context.Context, event, target string, direction int) error {
	user, local, _ := identity(s.cfg.Device.SIP)
	to, addr, err := identity(target)
	if err != nil {
		return err
	}
	floor, _ := strconv.Atoi(s.cfg.Floor)
	family, _ := strconv.Atoi(s.cfg.Device.Family)
	c := s.cfg.Dnake
	p := dnakeParams{App: "elev", Event: event, URL: "/elev/" + event, To: "sip:" + target, Elevator: &c.Elevator, Build: &c.Build, Unit: &c.Unit, Floor: &floor, Family: &family}
	if event == "join" {
		p = dnakeParams{URL: "/elev/join"}
	}
	if event == "appoint" {
		p.Direction = &direction
	}
	if event == "unlock" {
		zero := 0
		p.App = "talk"
		p.URL = "/talk/unlock"
		p.Index = &zero
		p.Host = user
		p.To = ""
		p.Elevator = nil
	}
	body, err := xml.MarshalIndent(p, "", "\t")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	req := sip.NewRequest(sip.MESSAGE, sip.Uri{Scheme: "sip", User: to, Host: addr.Addr().String(), Port: int(addr.Port())})
	req.SetTransport("UDP")
	req.Laddr = sip.Addr{IP: net.IP(local.Addr().AsSlice()), Port: int(local.Port())}
	from := &sip.FromHeader{Address: sip.Uri{Scheme: "sip", User: user, Host: local.Addr().String(), Port: int(local.Port())}}
	from.Params.Add("tag", sip.GenerateTagN(12))
	req.AppendHeader(from)
	req.AppendHeader(sip.NewHeader("Content-Type", "text/plain"))
	req.AppendHeader(&sip.CSeqHeader{SeqNo: 20, MethodName: sip.MESSAGE})
	req.SetBody(body)
	wait, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	res, err := s.native.client.Do(wait, req)
	// Record transport acknowledgement separately from physical door/lift
	// success. The site's resultCode semantics are not yet verified: retain
	// numeric codes for diagnosis without silently treating them as success.
	code, result := 0, "absent"
	if res != nil {
		code, result = res.StatusCode, dnakeResultCode(res.Body())
	}
	direct, scopeFloor := "none", "none"
	if p.Direction != nil {
		direct = strconv.Itoa(*p.Direction)
	}
	if p.Floor != nil {
		scopeFloor = strconv.Itoa(*p.Floor)
	}
	log.Printf("native_control event=%s target=%q floor=%s direct=%s sip=%d result_code=%s", event, target, scopeFloor, direct, code, result)
	if err != nil {
		return fmt.Errorf("%s result unknown (timeout or transport)", event)
	}
	if res == nil || res.StatusCode < 200 || res.StatusCode >= 300 {
		code := 0
		if res != nil {
			code = res.StatusCode
		}
		return fmt.Errorf("%s rejected, SIP %d", event, code)
	}
	return nil
}

// Do not persist arbitrary XML/body text (or assume what a numeric code means).
func dnakeResultCode(body []byte) string {
	if len(body) == 0 {
		return "absent"
	}
	if len(body) > 8192 {
		return "unparsed"
	}
	var result struct {
		XMLName xml.Name `xml:"params"`
		Code    *int     `xml:"resultCode"`
	}
	if xml.Unmarshal(body, &result) != nil {
		return "unparsed"
	}
	if result.Code == nil {
		return "absent"
	}
	return strconv.Itoa(*result.Code)
}
func (s *station) nativeManual(ctx context.Context, values url.Values) error {
	event := values.Get("event")
	if err := s.nativeCommand(ctx, event, values.Get("to")); err != nil {
		return err
	}
	if event == "unlock" && s.cfg.Auto != nil {
		s.mu.Lock()
		c := s.active
		var dlg *sipgo.DialogServerSession
		if c != nil && c.from == values.Get("to") {
			dlg = c.dialog
		}
		s.mu.Unlock()
		if dlg != nil {
			return c.hangup(ctx, dlg)
		}
	}
	return nil
}
func validResidentNumber(v string) bool {
	n, e := strconv.Atoi(v)
	return e == nil && n >= 0 && n <= 999 && !strings.HasPrefix(v, "+")
}
