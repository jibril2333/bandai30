package store

import (
	"context"
	"testing"
	"time"
)

// An install nobody has configured refreshes itself; switching a schedule off
// is a choice and must not fall back to the default.
func TestSettingsDefaultsAndOff(t *testing.T) {
	ctx, s := context.Background(), testStore(t)
	cfg, err := s.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Interval() != 7*24*time.Hour || cfg.Full() != 30*24*time.Hour || cfg.BackupEvery() != 24*time.Hour || cfg.BackupKeep != 14 {
		t.Errorf("defaults: %+v", cfg)
	}
	cfg.AutoInterval, cfg.FullInterval = "", "24h"
	if err := s.SaveSettings(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if cfg, err = s.GetSettings(ctx); err != nil || cfg.Interval() != 0 || cfg.Full() != 24*time.Hour {
		t.Errorf("after saving: %+v, %v", cfg, err)
	}
}
