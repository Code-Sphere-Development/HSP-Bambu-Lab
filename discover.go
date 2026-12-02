package main

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Bambu Lab printers announce themselves with SSDP-style NOTIFY messages to
// the multicast group 239.255.255.250, on UDP port 2021 (newer firmware) and
// 1990 (older). The plugin listens on both and also sends an M-SEARCH to
// provoke an answer. The header names (DevModel.bambu.com, ...) come from
// public descriptions of the announcement; they have not been verified
// against a real printer by this plugin's author.
const (
	ssdpGroup     = "239.255.255.250"
	ssdpTarget    = "urn:bambulab-com:device:3dprinter:1"
	maxDatagram   = 4096
	maxFound      = 64
	maxListenSock = 8
)

var ssdpPorts = []int{2021, 1990}

// found is a printer seen on the network.
type found struct {
	Serial    string
	Host      string
	Name      string
	ModelCode string
	Connect   string // "lan" or "cloud"
	Bind      string // "free" or "occupied"
}

// datagram is one received UDP packet.
type datagram struct {
	data []byte
	from netip.Addr
}

// datagramSource delivers the datagrams heard within d (or until ctx ends)
// and is replaced in tests.
type datagramSource func(ctx context.Context, d time.Duration) []datagram

// scanner searches the network for printers within d.
type scanner func(ctx context.Context, d time.Duration) []found

func (h *handler) scanFunc() scanner {
	if h.scan != nil {
		return h.scan
	}
	return func(ctx context.Context, d time.Duration) []found { return parseDatagrams(multicastSource(ctx, d)) }
}

// parseAnnouncement reads one NOTIFY or M-SEARCH response. The host is the
// sender's address, never the Location header: a printer announces only
// itself, and a forged header must not redirect the access code elsewhere.
func parseAnnouncement(dg datagram) (found, bool) {
	if len(dg.data) == 0 || len(dg.data) > maxDatagram || !isPrivate(dg.from) {
		return found{}, false
	}
	h := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(dg.data))
	sc.Buffer(make([]byte, 0, 1024), maxDatagram)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		if _, dup := h[k]; !dup {
			h[k] = strings.TrimSpace(v)
		}
	}
	if !strings.Contains(strings.ToLower(h["nt"]+h["st"]), "bambulab-com:device:3dprinter") {
		return found{}, false
	}
	usn := h["usn"]
	usn = strings.TrimPrefix(usn, "uuid:")
	usn, _, _ = strings.Cut(usn, "::")
	serial, err := normalizeSerial(usn)
	if err != nil {
		return found{}, false
	}
	f := found{Serial: serial, Host: dg.from.String(), ModelCode: h["devmodel.bambu.com"],
		Connect: strings.ToLower(h["devconnect.bambu.com"]), Bind: strings.ToLower(h["devbind.bambu.com"])}
	name := h["devname.bambu.com"]
	if validName(name) == nil && name != "" {
		f.Name = name
	}
	if len(f.ModelCode) > 16 || strings.ContainsAny(f.ModelCode, " \t") {
		f.ModelCode = ""
	}
	return f, true
}

// isPrivate accepts the host's own kind of network: RFC 1918 IPv4 only.
func isPrivate(a netip.Addr) bool {
	a = a.Unmap()
	return a.Is4() && a.IsPrivate()
}

// parseDatagrams turns announcements into a list sorted by name then serial,
// one entry per serial (the last announcement wins).
func parseDatagrams(dgs []datagram) []found {
	bySerial := map[string]found{}
	for _, dg := range dgs {
		f, ok := parseAnnouncement(dg)
		if !ok {
			continue
		}
		if _, exists := bySerial[f.Serial]; !exists && len(bySerial) >= maxFound {
			continue
		}
		bySerial[f.Serial] = f
	}
	out := make([]found, 0, len(bySerial))
	for _, f := range bySerial {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if a != b {
			return a < b
		}
		return out[i].Serial < out[j].Serial
	})
	return out
}

// mSearch is the request that makes printers answer.
func mSearch(port int) []byte {
	return []byte("M-SEARCH * HTTP/1.1\r\nHOST: " + ssdpGroup + ":" + strconv.Itoa(port) + "\r\nMAN: \"ssdp:discover\"\r\nMX: 3\r\nST: " + ssdpTarget + "\r\n\r\n")
}

// multicastInterfaces are the up, multicast-capable interfaces with a private
// IPv4 address, without loopback and container/VPN style names.
func multicastInterfaces() []net.Interface {
	all, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.Interface
	for _, ifc := range all {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagMulticast == 0 || ifc.Flags&net.FlagLoopback != 0 || skipInterface(ifc.Name) {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil && isPrivate(p.Addr()) {
				out = append(out, ifc)
				break
			}
		}
	}
	return out
}

func skipInterface(name string) bool {
	for _, p := range []string{"docker", "veth", "br-", "virbr", "tun", "utun", "wg", "tailscale", "zt", "vmnet", "vboxnet", "cni", "flannel"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// multicastSource listens on the announcement ports of every suitable
// interface for d and sends one M-SEARCH. It stops early when ctx ends.
func multicastSource(ctx context.Context, d time.Duration) []datagram {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	var (
		mu  sync.Mutex
		out []datagram
		wg  sync.WaitGroup
	)
	collect := func(pc *net.UDPConn) {
		defer wg.Done()
		defer pc.Close()
		buf := make([]byte, maxDatagram)
		for {
			_ = pc.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
			n, from, err := pc.ReadFromUDPAddrPort(buf)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					continue
				}
				return
			}
			mu.Lock()
			if len(out) < 4*maxFound {
				out = append(out, datagram{data: append([]byte(nil), buf[:n]...), from: from.Addr()})
			}
			mu.Unlock()
		}
	}
	socks := 0
	for _, ifc := range multicastInterfaces() {
		for _, port := range ssdpPorts {
			if socks >= maxListenSock {
				break
			}
			pc, err := net.ListenMulticastUDP("udp4", &ifc, &net.UDPAddr{IP: net.ParseIP(ssdpGroup), Port: port})
			if err != nil {
				continue
			}
			socks++
			wg.Add(1)
			go collect(pc)
		}
	}
	// One unicast socket for M-SEARCH and its answers.
	if pc, err := net.ListenUDP("udp4", &net.UDPAddr{}); err == nil {
		wg.Add(1)
		go collect(pc)
		for _, port := range ssdpPorts {
			_, _ = pc.WriteToUDP(mSearch(port), &net.UDPAddr{IP: net.ParseIP(ssdpGroup), Port: port})
		}
	}
	<-ctx.Done()
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	return out
}
