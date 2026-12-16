package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// cloudFile holds the Bambu account's token. It is the only place the token
// lives (plugin data directory, mode 0600, written atomically). The password
// is never stored; the token never appears in a log line, an error, a
// state, an action result or a diagnostic.
const cloudFile = "cloud.json"

type storedCloud struct {
	Version int    `json:"version"`
	Region  string `json:"region"`
	Token   string `json:"token"`
	UserID  string `json:"user_id"`           // MQTT user name ("u_123")
	Account string `json:"account,omitempty"` // e-mail the user logged in with, for display only
	Expires string `json:"expires,omitempty"` // RFC 3339, from the token if it says
	Saved   string `json:"saved"`
}

type cloudStore struct{ dir string }

func (s cloudStore) path() string { return filepath.Join(s.dir, cloudFile) }

// load returns nil for no file or no storage. Errors never hold file content.
func (s cloudStore) load() (*storedCloud, error) {
	if s.dir == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c storedCloud
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON", cloudFile)
	}
	if !validRegion(c.Region) || !validToken(c.Token) || !userIDRe.MatchString(c.UserID) {
		return nil, fmt.Errorf("%s holds an invalid login", cloudFile)
	}
	return &c, nil
}

func (s cloudStore) save(c storedCloud) error {
	if s.dir == "" {
		return errors.New("no data directory")
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	c.Version = 1
	if c.Saved == "" {
		c.Saved = time.Now().UTC().Format(time.RFC3339)
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, cloudFile+".*.tmp")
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

// remove deletes the file (logout). A missing file is fine.
func (s cloudStore) remove() error {
	if s.dir == "" {
		return nil
	}
	if err := os.Remove(s.path()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
