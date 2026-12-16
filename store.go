package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// storeFile is the list of printers added in the UI, in the plugin's data
// directory. It holds the access codes: mode 0600, written atomically.
const storeFile = "printers.json"

type storedPrinter struct {
	Serial      string `json:"serial"`
	Name        string `json:"name"`
	Host        string `json:"host"`
	AccessCode  string `json:"access_code"`
	Fingerprint string `json:"fingerprint"`
	Model       string `json:"model,omitempty"`
	// Mode is "cloud" or "auto"; absent means local (files written before
	// the cloud existed stay valid). Host, access code and fingerprint stay
	// when a printer is switched to the cloud, so switching back works.
	Mode string `json:"mode,omitempty"`
}

type storedList struct {
	Printers []storedPrinter `json:"printers"`
}

// store persists the printers. A zero dir means no storage.
type store struct{ dir string }

func (s store) path() string { return filepath.Join(s.dir, storeFile) }

// load reads the list. A missing file is an empty list. Records failing the
// same validation as new ones, and repeated serials, are skipped and
// reported in skipped ("#<n>: reason", never with values).
func (s store) load() (specs []spec, skipped []string, err error) {
	if s.dir == "" {
		return nil, nil, nil
	}
	raw, err := os.ReadFile(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var l storedList
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, nil, fmt.Errorf("%s is not valid JSON: %w", storeFile, err)
	}
	seen := map[string]bool{}
	for i, r := range l.Printers {
		var sp spec
		var err error
		mode := r.Mode
		switch {
		case mode == modeLocal:
			mode = ""
		case mode != "" && !validMode(mode):
			err = errors.New("unknown connection mode")
		}
		switch {
		case err != nil:
		case r.Host != "" || r.AccessCode != "" || r.Fingerprint != "" || mode != modeCloud:
			sp, err = buildSpec(r.Serial, r.Name, r.Host, r.AccessCode, r.Fingerprint, r.Model)
			if err == nil && r.Fingerprint == "" {
				err = errors.New("no pinned certificate")
			}
		default:
			sp, err = buildCloudSpec(r.Serial, r.Name, r.Model)
		}
		sp.Mode = mode
		if err == nil && seen[sp.Serial] {
			err = errors.New("serial number repeated")
		}
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("#%d: %v", i+1, err))
			continue
		}
		seen[sp.Serial] = true
		specs = append(specs, sp)
	}
	return specs, skipped, nil
}

// save writes the list atomically (temporary file in the same directory,
// synced, then renamed) with mode 0600.
func (s store) save(specs []spec) error {
	if s.dir == "" {
		return errors.New("no data directory")
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	l := storedList{Printers: make([]storedPrinter, 0, len(specs))}
	for _, p := range specs {
		if p.Mode == modeLocal {
			p.Mode = ""
		}
		l.Printers = append(l.Printers, storedPrinter{Serial: p.Serial, Name: p.Name, Host: p.Host,
			AccessCode: p.AccessCode, Fingerprint: p.Fingerprint, Model: p.Model, Mode: p.Mode})
	}
	raw, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, storeFile+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path())
}
