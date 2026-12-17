package main

import (
	"context"
	"net/netip"
	"time"
)

// Automatic local access for printers that were set up through the cloud
// (like ha-bambulab): the cloud's device list holds the LAN access code
// (dev_access_code) and the status report holds the printer's address
// (print.net.info[].ip). With both, the plugin checks the printer once
// locally and stores address, code and the certificate it presented (trust on
// first use). The mode stays "cloud": the status keeps coming through the
// cloud, only the camera uses the local access.

const (
	defaultAutoRetry = 10 * time.Minute
	defaultAutoSlow  = time.Hour
	autoFastTries    = 5 // failures in a row before the slow interval applies
)

// autoState is the bookkeeping of the automatic setup, guarded by printer.mu.
type autoState struct {
	done   chan struct{} // non-nil while an attempt runs; closed when it ends
	next   time.Time     // no new attempt before this time
	fails  int           // failed attempts in a row
	warned string        // error class already logged
}

func (h *handler) autoRetryEvery(fails int) time.Duration {
	if fails >= autoFastTries {
		if h.autoSlow > 0 {
			return h.autoSlow
		}
		return defaultAutoSlow
	}
	if h.autoRetry > 0 {
		return h.autoRetry
	}
	return defaultAutoRetry
}

// reportedLAN returns the printer's own address from print.net.info: the
// first entry with an IP other than 0. The number is the address in little
// endian byte order (ha-bambulab get_ip_address_from_int). Only private IPv4
// addresses are accepted: the address comes through the cloud, so it must not
// make the plugin connect to arbitrary hosts.
func reportedLAN(st *printState) (string, bool) {
	info, _ := st.path("net", "info").([]any)
	for _, e := range info {
		m, _ := e.(map[string]any)
		f, ok := toFloat(m["ip"])
		if !ok || f == 0 {
			continue
		}
		return lanFromInt(f)
	}
	return "", false
}

func lanFromInt(f float64) (string, bool) {
	if f < 1 || f > 4294967295 || f != float64(uint32(f)) {
		return "", false
	}
	n := uint32(f)
	a := netip.AddrFrom4([4]byte{byte(n), byte(n >> 8), byte(n >> 16), byte(n >> 24)})
	if !a.IsPrivate() && !a.IsLinkLocalUnicast() {
		return "", false
	}
	return a.String(), true
}

// maybeAutoLocal looks, after every status report, whether a cloud printer
// needs its local access set up or its address updated, and starts at most
// one attempt in the background. It never blocks the receive path.
func (p *printer) maybeAutoLocal() {
	p.mu.Lock()
	sp := p.spec
	if sp.mode() != modeCloud || p.auto.done != nil || p.ctx == nil || p.ctx.Err() != nil {
		p.mu.Unlock()
		return
	}
	host, ok := reportedLAN(p.st)
	if !ok || (sp.hasLocal() && host == sp.Host) || p.h.now().Before(p.auto.next) {
		p.mu.Unlock()
		return
	}
	done := make(chan struct{})
	p.auto.done = done
	ctx := p.ctx
	p.mu.Unlock()
	go func() {
		defer close(done)
		p.autoLocal(ctx, host)
		p.mu.Lock()
		p.auto.done = nil
		p.mu.Unlock()
	}()
}

// waitAuto waits (briefly) for a running attempt; the printer's context is
// cancelled by then.
func (p *printer) waitAuto() {
	p.mu.Lock()
	done := p.auto.done
	p.mu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

// autoFail records a failed attempt and logs one line per error class.
func (p *printer) autoFail(class, msg string) {
	p.mu.Lock()
	p.auto.fails++
	p.auto.next = p.h.now().Add(p.h.autoRetryEvery(p.auto.fails))
	changed := p.auto.warned != class
	p.auto.warned = class
	name := p.spec.Name
	p.mu.Unlock()
	if changed {
		p.h.out.Logf("warn", "%s: local setup: %s", name, msg)
	}
}

func (p *printer) autoLocal(ctx context.Context, host string) {
	sp := p.snapshot()
	moved := sp.hasLocal() // known printer, new address: check with the pinned certificate
	if !moved {
		code, err := p.h.cloudAccessCode(ctx, sp.Serial)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			p.autoFail("cloud-"+cloudCode(err), "the access code could not be read from the cloud")
			return
		case code == "":
			p.autoFail("nocode", "the cloud has no access code for this printer")
			return
		}
		sp.AccessCode = code
		// Nobody confirmed this address: the code only goes to a printer
		// whose certificate Bambu Lab signed.
		sp.verifyCA = true
	}
	sp.Host = host
	pctx, cancel := context.WithTimeout(ctx, p.h.probeTimeout()+loginTimeout)
	defer cancel()
	fp, _, err := p.h.probe(pctx, sp)
	if ctx.Err() != nil {
		return
	}
	if err == nil && moved && fp != sp.Fingerprint {
		err = errPin
	}
	if err != nil {
		p.autoFail("probe-"+errClass(err), "the printer could not be checked at the reported address ("+describe(err)+")")
		return
	}
	p.mu.Lock()
	old := p.spec
	// The printer may have changed meanwhile (removed, set up by hand, mode).
	if old.mode() != modeCloud || old.hasLocal() != moved || p.ctx != ctx {
		p.mu.Unlock()
		return
	}
	p.spec.Host = host
	if !moved {
		p.spec.AccessCode, p.spec.Fingerprint = sp.AccessCode, fp
	}
	p.mu.Unlock()
	if err := p.h.saveStore(); err != nil {
		// Take back only what was set here, and only if it is still there.
		p.mu.Lock()
		if p.spec.Host == host {
			p.spec.Host = old.Host
			if !moved && p.spec.Fingerprint == fp {
				p.spec.AccessCode, p.spec.Fingerprint = old.AccessCode, old.Fingerprint
			}
		}
		p.mu.Unlock()
		p.autoFail("store", "saving failed")
		return
	}
	p.mu.Lock()
	p.auto.fails, p.auto.warned, p.auto.next = 0, "", time.Time{}
	name := p.spec.Name
	p.mu.Unlock()
	if moved {
		p.h.out.Logf("info", "%s has a new address: %s", name, host)
	} else {
		p.h.out.Logf("info", "%s: local access set up automatically (camera available)", name)
	}
	p.flush() // the camera becomes available
}

// cloudAccessCode returns the access code of a printer from the cached device
// list; if the cache has none it asks the cloud once (rate limited there).
func (h *handler) cloudAccessCode(ctx context.Context, serial string) (string, error) {
	find := func(list []cloudDevice) (string, bool) {
		for _, d := range list {
			if d.Serial == serial {
				return d.AccessCode, true
			}
		}
		return "", false
	}
	list, _, err := h.cloudDevices(ctx, false)
	if err != nil {
		return "", err
	}
	if code, ok := find(list); ok && code != "" {
		return code, nil
	}
	list, _, err = h.cloudDevices(ctx, true)
	if err != nil {
		return "", err
	}
	if code, ok := find(list); ok {
		return code, nil
	}
	return "", errNotBound
}
