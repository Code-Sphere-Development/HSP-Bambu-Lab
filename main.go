// Command plugin-bambulab connects HomeSphere to Bambu Lab 3D printers: in
// LAN mode (MQTT over TLS on the printer) and through the Bambu cloud (see
// plugin/plugin.yaml).
package main

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// sink is what the handler reports to (the SDK client).
type sink interface {
	UpsertDevice(pluginsdk.Device) error
	RemoveDevice(extID string) error
	StateWithReason(extCapID string, avail pluginsdk.Availability, reason string, reported any) error
	Logf(level, format string, args ...any)
}

type handler struct {
	mu      sync.Mutex
	out     sink
	ctx     context.Context
	locale  string
	cfg     config
	dataDir string              // "" without storage
	printer map[string]*printer // by serial number
	addMu   sync.Mutex          // one add at a time
	scanMu  sync.Mutex          // one network search at a time

	cl *cloudState // the Bambu account (cloud.go)

	// Seams (zero values select the real ones).
	link        linker
	cloudLink   linker                        // cloud broker, a *cloudLinker if nil
	cloudAPIFn  func(region string) *cloudAPI // HTTP client of a region
	nowFn       func() time.Time
	localRetry  time.Duration // how often an automatic printer on the cloud tries its local way, 5 min if zero
	scan        scanner
	backoffBase time.Duration // first reconnect delay, 2 s if zero
	cmdRefresh  time.Duration // second status request after a command, 2 s if zero
	probeWait   time.Duration // wait for the first report when adding, 6 s if zero
	autoRetry   time.Duration // wait after a failed automatic local setup, 10 min if zero (autolocal.go)
	autoSlow    time.Duration // the same after autoFastTries failures in a row, 1 h if zero
}

func main() { pluginsdk.Run("bambulab", &handler{}) }

func (h *handler) Start(ctx context.Context, c *pluginsdk.Client, raw json.RawMessage) error {
	h.mu.Lock()
	h.locale = c.Locale()
	if h.dataDir == "" {
		h.dataDir = os.Getenv(pluginsdk.EnvData)
	}
	h.mu.Unlock()
	return h.start(ctx, c, raw)
}

// start returns at once; the printers connect in their own goroutines.
func (h *handler) start(ctx context.Context, out sink, raw json.RawMessage) error {
	cfg, err := parseConfig(raw)
	if err != nil {
		out.Logf("warn", "Bambu Lab plugin configuration invalid: %v", err)
		cfg = defaultConfig()
	}
	h.mu.Lock()
	h.out, h.ctx, h.cfg = out, ctx, cfg
	h.printer = map[string]*printer{}
	if h.link == nil {
		h.link = pahoLinker{}
	}
	if h.cloudLink == nil {
		h.cloudLink = &cloudLinker{h: h}
	}
	h.mu.Unlock()
	h.loadCloud()
	specs, skipped, err := store{h.dataDir}.load()
	if err != nil {
		out.Logf("warn", "reading the stored printers failed: %v", err)
	}
	for _, s := range skipped {
		out.Logf("warn", "skipped a stored printer, %s", s)
	}
	for _, sp := range specs {
		h.startPrinter(sp)
	}
	return nil
}

// ConfigChanged applies a new configuration live. An invalid one is
// rejected and the running configuration stays.
func (h *handler) ConfigChanged(_ context.Context, raw json.RawMessage) error {
	cfg, err := parseConfig(raw)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.cfg = cfg
	h.mu.Unlock()
	return nil
}

func (h *handler) config() config {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg
}

func (h *handler) get(serial string) *printer {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.printer[serial]
}

// printers returns the printers sorted by name, then serial.
func (h *handler) printers() []*printer {
	h.mu.Lock()
	list := make([]*printer, 0, len(h.printer))
	for _, p := range h.printer {
		list = append(list, p)
	}
	h.mu.Unlock()
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i].snapshot(), list[j].snapshot()
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Serial < b.Serial
	})
	return list
}

// saveStore persists the printers (called without p.mu held).
func (h *handler) saveStore() error {
	var specs []spec
	for _, p := range h.printers() {
		specs = append(specs, p.snapshot())
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Serial < specs[j].Serial })
	return store{h.dataDir}.save(specs)
}

// Snapshot: printers with RTSP have live video only (Stream); the P1 and A1
// series deliver still images, the latest one is returned.
func (h *handler) Snapshot(ctx context.Context, extCapID string) ([]byte, string, error) {
	if serial, key, ok := strings.Cut(extCapID, "/"); ok && key == keyCamera {
		p := h.get(serial)
		if p == nil {
			return nil, "", pluginsdk.Errorf("snapshot_unavailable", "the printer camera offers live video only")
		}
		img, err := p.snapshotJPEG(ctx)
		return img, "image/jpeg", err
	}
	return nil, "", pluginsdk.Errorf("unsupported", "the Bambu Lab plugin has no snapshots")
}
