package main

import (
	"errors"
	"net/netip"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// spec is one printer added in the UI. AccessCode is the LAN-mode password
// shown on the printer; it is a long-lived device credential kept only in
// the plugin's data directory (printers.json, mode 0600) and never logged
// or returned.
type spec struct {
	Serial      string
	Name        string
	Host        string
	AccessCode  string
	Fingerprint string // pinned SHA-256 of the printer's certificate (AA:BB:...)
	// verifyCA (never stored): while no fingerprint is pinned, the printer's
	// certificate must be signed by Bambu Lab (bambuca.go). Set for the
	// automatic local setup, where nobody typed the access code for this address.
	verifyCA bool
	Model    string // model code from the network search ("C12"), "" if unknown
	// Mode is how the printer is reached: modeLocal (also ""), modeCloud or
	// modeAuto (local first, the cloud as fallback). A cloud-only printer has
	// no Host, AccessCode and Fingerprint.
	Mode string
}

// Connection modes of a printer.
const (
	modeLocal = "local"
	modeCloud = "cloud"
	modeAuto  = "auto"
)

func validMode(m string) bool { return m == modeLocal || m == modeCloud || m == modeAuto }

// mode returns the connection mode; printers stored before the cloud
// existed have none and are local.
func (s spec) mode() string {
	if s.Mode == "" {
		return modeLocal
	}
	return s.Mode
}

// hasLocal says whether the printer has what a local connection needs.
func (s spec) hasLocal() bool { return s.Host != "" && s.AccessCode != "" && s.Fingerprint != "" }

const (
	maxNameLen  = 64
	maxPrinters = 32
	maxHostLen  = 253
)

var (
	serialRe = regexp.MustCompile(`^[0-9A-Za-z]{10,24}$`)
	fpRe     = regexp.MustCompile(`^([0-9A-F]{2}:){31}[0-9A-F]{2}$`)
)

var (
	errSerial     = errors.New("serial number must be 10-24 letters and digits")
	errHost       = errors.New("host must be an IP address or host name")
	errAccessCode = errors.New("access code must be 4-32 characters without spaces")
	errName       = errors.New("name must be at most 64 characters without control characters")
)

func normalizeSerial(s string) (string, error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if !serialRe.MatchString(s) {
		return "", errSerial
	}
	return s, nil
}

func validHost(h string) bool {
	if h == "" || len(h) > maxHostLen {
		return false
	}
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Zone() == ""
	}
	for _, l := range strings.Split(h, ".") {
		if l == "" || len(l) > 63 || strings.HasPrefix(l, "-") || strings.HasSuffix(l, "-") {
			return false
		}
		for _, r := range l {
			if !(r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
				return false
			}
		}
	}
	return true
}

func validAccessCode(c string) bool {
	if n := len(c); n < 4 || n > 32 {
		return false
	}
	for _, r := range c {
		if r > unicode.MaxASCII || !unicode.IsPrint(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func validName(n string) error {
	if utf8.RuneCountInString(n) > maxNameLen {
		return errName
	}
	for _, r := range n {
		if unicode.IsControl(r) {
			return errName
		}
	}
	return nil
}

// buildSpec validates and normalizes the fields of a printer.
func buildSpec(serial, name, host, code, fingerprint, model string) (spec, error) {
	sn, err := normalizeSerial(serial)
	if err != nil {
		return spec{}, err
	}
	host = strings.TrimSpace(host)
	if !validHost(host) {
		return spec{}, errHost
	}
	if !validAccessCode(code) {
		return spec{}, errAccessCode
	}
	name = strings.TrimSpace(name)
	if err := validName(name); err != nil {
		return spec{}, err
	}
	if fingerprint != "" && !fpRe.MatchString(fingerprint) {
		return spec{}, errors.New("invalid certificate fingerprint")
	}
	model = strings.TrimSpace(model)
	if len(model) > 16 || strings.ContainsAny(model, " \t\r\n") {
		model = ""
	}
	s := spec{Serial: sn, Name: name, Host: host, AccessCode: code, Fingerprint: fingerprint, Model: model}
	if s.Name == "" {
		s.Name = defaultName(s)
	}
	return s, nil
}

// extID is the stable HomeSphere device ID; it depends on the serial number
// only, so renaming or a new IP address keeps history and assignments.
func (s spec) extID() string { return "bambu-" + strings.ToLower(s.Serial) }

// defaultName is "Bambu P1S 6789": brand, model and the last digits of the serial.
func defaultName(s spec) string {
	tail := s.Serial
	if len(tail) > 4 {
		tail = tail[len(tail)-4:]
	}
	m := modelName(s.Model, s.Serial)
	if m == "" {
		return "Bambu " + tail
	}
	return "Bambu " + m + " " + tail
}

// buildCloudSpec validates a printer that is reached through the cloud only.
func buildCloudSpec(serial, name, model string) (spec, error) {
	sn, err := normalizeSerial(serial)
	if err != nil {
		return spec{}, err
	}
	name = strings.TrimSpace(name)
	if err := validName(name); err != nil {
		return spec{}, err
	}
	model = strings.TrimSpace(model)
	if len(model) > 16 || strings.ContainsAny(model, " \t\r\n") {
		model = ""
	}
	s := spec{Serial: sn, Name: name, Model: model, Mode: modeCloud}
	if s.Name == "" {
		s.Name = defaultName(s)
	}
	return s, nil
}
