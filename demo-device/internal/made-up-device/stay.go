package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/keep"
)

// saveAfter is how long after something was done the phone is saved. The real one waits for as long as the service says, minutes.
const saveAfter = time.Second

// stay is a phone that stays (docs/contracts/phones-v1). What it says to the service is the real thing (internal/keep), only its data
// is made up: how much was done in it, and which part of the recording it shows.
type stay struct {
	*keep.Service
	file string
	data struct {
		Did   int    `json:"did"`
		Shows string `json:"shows"`
		// Apps are those of the phone of its owner, each with how much was done until then.
		Apps map[string]int `json:"apps,omitempty"`
	}
}

// stays is nil for a phone that does not stay. Without its data none starts.
func stays(ctx context.Context, address, key string) (*stay, error) {
	if address == "" && key == "" {
		return nil, nil
	}
	service, err := keep.New(address, key)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "stays-")
	if err != nil {
		return nil, err
	}
	s := &stay{Service: service, file: filepath.Join(dir, "data")}
	if err := s.Begin(ctx); err != nil {
		return nil, err
	}
	if s.Data == nil {
		log.Print("made-up device: a new phone")
		return s, nil
	}
	err = s.Fetch(ctx, s.file)
	if err == nil {
		var raw []byte
		if raw, err = os.ReadFile(s.file); err == nil && json.Unmarshal(raw, &s.data) != nil {
			err = keep.ErrUnreadable
		}
	}
	if errors.Is(err, keep.ErrUnreadable) {
		return nil, errors.Join(err, s.Done(ctx, time.Now().Add(10*time.Second), keep.Unreadable, nil))
	}
	if err != nil {
		return nil, err
	}
	log.Printf("made-up device: goes on after %d events", s.data.Did)
	return s, nil
}

// save takes the phone as it is now.
func (s *stay) save(ctx context.Context, d *device, until time.Time) error {
	now := s.data
	now.Did += d.did
	now.Shows = d.name
	if d.whole != nil {
		now.Shows, now.Apps = d.whole.shows(d.name), d.whole.data(now.Did)
	}
	raw, err := json.Marshal(now)
	if err != nil {
		return err
	}
	if err := os.WriteFile(s.file, raw, 0o600); err != nil {
		return err
	}
	head := keep.Head{Recipe: "iphone-1", System: "26.5"}
	if d.android {
		head = keep.Head{Recipe: "android-1", System: "34"}
	}
	if err := s.Save(ctx, s.Number(s.file, head), until, 0); err != nil {
		return err
	}
	log.Printf("made-up device: saved %d events", now.Did)
	return nil
}

// end is the last thing: the service then takes the machine away.
func (s *stay) end(ctx context.Context, d *device) error {
	until := time.Now().Add(time.Duration(s.Ends) * time.Second)
	why := ""
	err := s.save(ctx, d, until)
	if err != nil {
		why = keep.NotSent
	}
	var apps map[string]string
	if d.whole != nil {
		apps = d.whole.says
	}
	return errors.Join(err, s.Done(ctx, until, why, apps))
}
