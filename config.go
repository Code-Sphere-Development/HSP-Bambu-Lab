package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	defaultScanSeconds    = 8
	minScanSeconds        = 3
	maxScanSeconds        = 30
	defaultRefreshMinutes = 5
	minRefreshMinutes     = 1
	maxRefreshMinutes     = 60
)

// config is the plugin configuration (plugin/schema.json), defaults applied.
type config struct {
	ScanSeconds    int // how long the network search listens for printers
	RefreshMinutes int // how often the full status is requested from a printer
}

func defaultConfig() config {
	return config{ScanSeconds: defaultScanSeconds, RefreshMinutes: defaultRefreshMinutes}
}

func (c config) scanFor() time.Duration      { return time.Duration(c.ScanSeconds) * time.Second }
func (c config) refreshEvery() time.Duration { return time.Duration(c.RefreshMinutes) * time.Minute }

// parseConfig validates the configuration; missing values get their defaults.
func parseConfig(raw json.RawMessage) (config, error) {
	var in struct {
		ScanSeconds    *int `json:"scan_seconds"`
		RefreshMinutes *int `json:"refresh_minutes"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return config{}, errors.New("configuration is not a JSON object of the expected shape")
		}
	}
	c := defaultConfig()
	if p := in.ScanSeconds; p != nil {
		if *p < minScanSeconds || *p > maxScanSeconds {
			return config{}, fmt.Errorf("configuration: scan_seconds must be between %d and %d", minScanSeconds, maxScanSeconds)
		}
		c.ScanSeconds = *p
	}
	if p := in.RefreshMinutes; p != nil {
		if *p < minRefreshMinutes || *p > maxRefreshMinutes {
			return config{}, fmt.Errorf("configuration: refresh_minutes must be between %d and %d", minRefreshMinutes, maxRefreshMinutes)
		}
		c.RefreshMinutes = *p
	}
	return c, nil
}
