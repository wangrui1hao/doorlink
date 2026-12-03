package main

import (
	"context"
	"log"
	"time"

	"github.com/emiago/sipgo"
)

// Timers belong to the active SIP dialog. A partial control failure does not
// start the automatic hangup timer or repeat the already accepted door action.
func (s *station) autoActions(ctx context.Context, c *call, d *sipgo.DialogServerSession) {
	policy := s.cfg.Auto
	if !waitForCall(ctx, time.Until(c.when.Add(time.Duration(policy.UnlockSeconds)*time.Second))) {
		return
	}
	c.trace("control_requested")
	if err := s.nativeCommand(ctx, "unlock", c.from); err != nil {
		c.trace("control_unconfirmed")
		log.Printf("automatic control failed: %v", err)
		return
	}
	c.trace("control_accepted")
	if waitForCall(ctx, time.Duration(policy.HangupSeconds)*time.Second) {
		if err := c.hangup(ctx, d); err != nil {
			log.Printf("automatic hangup: %v", err)
		}
	}
}
func waitForCall(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}
