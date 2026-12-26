// SPDX-License-Identifier: Apache-2.0
package updater

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Agent is what the agent's side of an update needs from the node agent.
type Agent interface {
	// SetUpdateHold takes no new requests while on (not the volunteer's pause switch, and not saved).
	SetUpdateHold(on bool)
	InFlight() int
	Connected() bool
	EngineHealthy() bool
}

// AgentSide answers the updater's requests in the agent's folder (files.go): it holds while HoldFile
// asks it to, runs the speed test once when VerifyFile names this agent's version, and reports in
// AgentFile while either request exists. It runs in the agent, unprivileged.
type AgentSide struct {
	Dir     string // the agent's data folder
	Version string // this agent's (node.Version)
	Agent   Agent
	// Speed runs the speed test on the engine and returns its decode speed (setup.SpeedTest).
	Speed  func(ctx context.Context) (float64, error)
	MinTPS float64 // setup.MinDecodeTPS
	Log    *slog.Logger
	Now    func() time.Time
	Poll   time.Duration // default 5 s

	mu      sync.Mutex
	holding bool
	speed   *SpeedResult
	testing bool
}

// Run answers until ctx ends; it then lets go of a hold.
func (s *AgentSide) Run(ctx context.Context) {
	s.defaults()
	defer s.setHold(false)
	for {
		s.tick(ctx)
		if !sleep(ctx, s.Poll) {
			return
		}
	}
}

func (s *AgentSide) defaults() {
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.Poll <= 0 {
		s.Poll = 5 * time.Second
	}
	if s.Log == nil {
		s.Log = slog.New(slog.DiscardHandler)
	}
}

func (s *AgentSide) setHold(on bool) {
	s.mu.Lock()
	changed := s.holding != on
	s.holding = on
	s.mu.Unlock()
	if changed {
		s.Agent.SetUpdateHold(on)
		if on {
			s.Log.Info("holding for an update: no new requests; requests in flight finish")
		} else {
			s.Log.Info("the update hold ended")
		}
	}
}

// tick reads the requests once and answers them.
func (s *AgentSide) tick(ctx context.Context) {
	s.defaults()
	now := s.Now()
	var h Hold
	herr := readJSON(filepath.Join(s.Dir, HoldFile), &h)
	hold := herr == nil && now.Before(h.Until)
	if herr != nil && !errors.Is(herr, os.ErrNotExist) {
		s.Log.Warn("update hold unreadable; ignored", "err", herr)
	}
	s.setHold(hold)
	var v Verify
	verr := readJSON(filepath.Join(s.Dir, VerifyFile), &v)
	verify := verr == nil && v.Version == s.Version
	if verify && s.Agent.EngineHealthy() {
		s.startSpeed(ctx, max(s.MinTPS, v.MinTPS))
	}
	if herr != nil && verr != nil {
		return // no request: nothing to answer
	}
	s.mu.Lock()
	r := AgentReport{At: now, Version: s.Version, Holding: s.holding, InFlight: s.Agent.InFlight(), Connected: s.Agent.Connected()}
	if s.speed != nil {
		c := *s.speed
		r.Speed = &c
	}
	s.mu.Unlock()
	if err := writeJSON(filepath.Join(s.Dir, AgentFile), r, 0o644); err != nil {
		s.Log.Warn("cannot answer the updater", "err", err)
	}
}

// startSpeed runs the speed test once, in the background, against minTPS.
func (s *AgentSide) startSpeed(ctx context.Context, minTPS float64) {
	s.mu.Lock()
	if s.testing || s.speed != nil {
		s.mu.Unlock()
		return
	}
	s.testing = true
	s.mu.Unlock()
	go func() {
		s.Log.Info("speed test for the update")
		tps, err := s.Speed(ctx)
		res := &SpeedResult{Version: s.Version, At: s.Now(), TPS: tps}
		switch {
		case err != nil:
			res.Error = err.Error()
		case tps < minTPS:
			res.Error = fmt.Sprintf("%.1f tokens/s after a long prompt; the network needs at least %g", tps, minTPS)
		default:
			res.OK = true
		}
		s.Log.Info("speed test for the update done", "tps", tps, "ok", res.OK, "err", res.Error)
		s.mu.Lock()
		s.testing = false
		if ctx.Err() == nil {
			s.speed = res
		}
		s.mu.Unlock()
	}()
}
