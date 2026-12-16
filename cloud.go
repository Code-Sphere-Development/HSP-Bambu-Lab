package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sort"
	"sync"
	"time"
)

const (
	loginWindow      = 10 * time.Minute
	maxLoginAttempts = 6 // password, code and token logins together, per window
	sessionTTL       = 10 * time.Minute
	maxSessions      = 4
	maxCodeTries     = 5
	resendEvery      = 30 * time.Second
	deviceCacheTTL   = 5 * time.Minute  // the printer list is not asked for more often
	deviceMinGap     = 30 * time.Second // not even when the page asks again
	loginTimeout     = 40 * time.Second
	defaultLocalTry  = 5 * time.Minute
)

// cloudState is the Bambu account the plugin is logged in to, the logins in
// progress and the cached printer list. The token only lives in acct (and in
// cloud.json); no function here returns it except cloudCreds, which only the
// MQTT connection calls.
type cloudState struct {
	mu       sync.Mutex
	acct     *storedCloud // nil: not logged in
	expired  bool         // the cloud (or the token's own expiry) says the login no longer works
	warned   bool
	sessions map[string]*loginSession
	attempts []time.Time
	wake     chan struct{} // closed and replaced when the login changes

	devs     []cloudDevice
	haveDevs bool
	devsAt   time.Time // last successful fetch
	lastTry  time.Time // last fetch attempt
	fetchMu  sync.Mutex
}

// loginSession is a login waiting for a code. The password is not part of it.
type loginSession struct {
	mu       sync.Mutex // held while a request of this login runs
	kind     string     // "code" or "tfa"
	region   string
	account  string
	tfaKey   string
	expires  time.Time
	tries    int
	lastSend time.Time
}

func (h *handler) now() time.Time {
	if h.nowFn != nil {
		return h.nowFn()
	}
	return time.Now()
}

func (h *handler) cloudLinker() linker {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cloudLink == nil {
		h.cloudLink = &cloudLinker{h: h}
	}
	return h.cloudLink
}

func (h *handler) localRetryEvery() time.Duration {
	if h.localRetry > 0 {
		return h.localRetry
	}
	return defaultLocalTry
}

func (h *handler) api(region string) *cloudAPI {
	if h.cloudAPIFn != nil {
		return h.cloudAPIFn(region)
	}
	return newCloudAPI(region)
}

func (h *handler) cloudSt() *cloudState {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cl == nil {
		h.cl = &cloudState{sessions: map[string]*loginSession{}, wake: make(chan struct{})}
	}
	return h.cl
}

// loadCloud reads the stored login at startup.
func (h *handler) loadCloud() {
	cl := h.cloudSt()
	c, err := cloudStore{h.dataDir}.load()
	if err != nil {
		h.out.Logf("warn", "reading the stored Bambu cloud login failed: %v", err)
		return
	}
	if c == nil {
		return
	}
	cl.mu.Lock()
	cl.acct = c
	cl.expired = h.tokenPast(c)
	cl.mu.Unlock()
}

func (h *handler) tokenPast(c *storedCloud) bool {
	if c.Expires == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339, c.Expires)
	return err == nil && !h.now().Before(t)
}

// cloudWake returns a channel that is closed when the login changes.
func (h *handler) cloudWake() <-chan struct{} {
	cl := h.cloudSt()
	cl.mu.Lock()
	defer cl.mu.Unlock()
	return cl.wake
}

func (cl *cloudState) bumpLocked() {
	close(cl.wake)
	cl.wake = make(chan struct{})
}

// cloudCreds hands the MQTT connection what it logs in with. errCloudLogin
// without an account, errCloudAuth if the login is known not to work.
func (h *handler) cloudCreds() (cloudCred, error) {
	cl := h.cloudSt()
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if cl.acct == nil {
		return cloudCred{}, errCloudLogin
	}
	if cl.expired || h.tokenPast(cl.acct) {
		return cloudCred{}, errCloudAuth
	}
	return cloudCred{region: cl.acct.Region, userID: cl.acct.UserID, token: cl.acct.Token}, nil
}

// cloudExpired records that the cloud does not accept the login any more.
// Nothing contacts the cloud with this token until a new login.
func (h *handler) cloudExpired() {
	cl := h.cloudSt()
	cl.mu.Lock()
	first := !cl.expired
	cl.expired = true
	cl.mu.Unlock()
	if first && h.out != nil {
		h.out.Logf("warn", "the Bambu cloud login has expired or was rejected; please log in again")
	}
}

// allowLogin counts a login attempt against the rate limit.
func (h *handler) allowLogin() bool {
	cl := h.cloudSt()
	cl.mu.Lock()
	defer cl.mu.Unlock()
	now := h.now()
	keep := cl.attempts[:0]
	for _, t := range cl.attempts {
		if now.Sub(t) < loginWindow {
			keep = append(keep, t)
		}
	}
	cl.attempts = keep
	if len(cl.attempts) >= maxLoginAttempts {
		return false
	}
	cl.attempts = append(cl.attempts, now)
	return true
}

func randomID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// newSession stores a login waiting for a code and returns its ID.
func (h *handler) newSession(s *loginSession) (string, error) {
	cl := h.cloudSt()
	cl.mu.Lock()
	defer cl.mu.Unlock()
	now := h.now()
	for id, o := range cl.sessions {
		if now.After(o.expires) {
			delete(cl.sessions, id)
		}
	}
	if len(cl.sessions) >= maxSessions {
		return "", errors.New("too many logins in progress")
	}
	s.expires = now.Add(sessionTTL)
	id := randomID()
	cl.sessions[id] = s
	return id, nil
}

func (h *handler) session(id string) *loginSession {
	cl := h.cloudSt()
	cl.mu.Lock()
	defer cl.mu.Unlock()
	s := cl.sessions[id]
	if s != nil && h.now().After(s.expires) {
		delete(cl.sessions, id)
		return nil
	}
	return s
}

func (h *handler) dropSession(id string) {
	cl := h.cloudSt()
	cl.mu.Lock()
	delete(cl.sessions, id)
	cl.mu.Unlock()
}

// cloudDevices returns the printers bound to the account. The list is cached
// (5 minutes) and fetched at most every 30 seconds even when force is set:
// the cloud is not polled. cached says the answer is not fresh.
func (h *handler) cloudDevices(ctx context.Context, force bool) (list []cloudDevice, cached bool, err error) {
	cl := h.cloudSt()
	cl.fetchMu.Lock()
	defer cl.fetchMu.Unlock()
	cl.mu.Lock()
	acct, expired := cl.acct, cl.expired
	have, at, last := cl.haveDevs, cl.devsAt, cl.lastTry
	cached = true
	list = append([]cloudDevice(nil), cl.devs...)
	cl.mu.Unlock()
	if acct == nil {
		return nil, false, errCloudLogin
	}
	if expired {
		return nil, false, errTokenRejected
	}
	now := h.now()
	if have && (now.Sub(at) < deviceCacheTTL && !force || now.Sub(last) < deviceMinGap) {
		return list, true, nil
	}
	cl.mu.Lock()
	cl.lastTry = now
	cl.mu.Unlock()
	devs, err := h.api(acct.Region).devices(ctx, acct.Token)
	if err != nil {
		if errors.Is(err, errTokenRejected) {
			h.cloudExpired()
		}
		if have {
			return list, true, err
		}
		return nil, false, err
	}
	sort.Slice(devs, func(i, j int) bool {
		if devs[i].Name != devs[j].Name {
			return devs[i].Name < devs[j].Name
		}
		return devs[i].Serial < devs[j].Serial
	})
	cl.mu.Lock()
	cl.devs, cl.haveDevs, cl.devsAt = devs, true, now
	cl.mu.Unlock()
	return devs, false, nil
}

// cloudDevice looks a serial number up in the account's printers.
func (h *handler) cloudBound(ctx context.Context, serial string) (cloudDevice, error) {
	list, _, err := h.cloudDevices(ctx, false)
	if err != nil {
		return cloudDevice{}, err
	}
	for _, d := range list {
		if d.Serial == serial {
			return d, nil
		}
	}
	// The cached list may be old: look once more (rate limited).
	list, _, err = h.cloudDevices(ctx, true)
	if err != nil {
		return cloudDevice{}, err
	}
	for _, d := range list {
		if d.Serial == serial {
			return d, nil
		}
	}
	return cloudDevice{}, errNotBound
}

var errNotBound = errors.New("the printer is not bound to this account")
