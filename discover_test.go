package main

import (
	"context"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func notify(serial, name, model string) string {
	return "NOTIFY * HTTP/1.1\r\nHOST: 239.255.255.250:1990\r\nCache-Control: max-age=1800\r\nLocation: 192.168.1.40\r\n" +
		"NT: urn:bambulab-com:device:3dprinter:1\r\nNTS: ssdp:alive\r\nUSN: " + serial + "\r\nDevModel.bambu.com: " + model +
		"\r\nDevName.bambu.com: " + name + "\r\nDevConnect.bambu.com: lan\r\nDevBind.bambu.com: free\r\n\r\n"
}

func dg(s, from string) datagram { return datagram{data: []byte(s), from: netip.MustParseAddr(from)} }

func TestParseAnnouncement(t *testing.T) {
	f, ok := parseAnnouncement(dg(notify(testSerial, "Werkstatt", "C12"), "192.168.1.40"))
	if !ok || f.Serial != testSerial || f.Host != "192.168.1.40" || f.Name != "Werkstatt" || f.ModelCode != "C12" || f.Connect != "lan" || f.Bind != "free" {
		t.Fatalf("%+v ok=%v", f, ok)
	}
	// Answer to an M-SEARCH with uuid: prefix and :: suffix in the USN, and ST instead of NT.
	resp := "HTTP/1.1 200 OK\r\nST: urn:bambulab-com:device:3dprinter:1\r\nUSN: uuid:" + testSerial + "::urn:bambulab-com:device:3dprinter:1\r\n\r\n"
	if f, ok := parseAnnouncement(dg(resp, "10.1.2.3")); !ok || f.Serial != testSerial {
		t.Errorf("response: %+v %v", f, ok)
	}
}

func TestParseAnnouncementRejects(t *testing.T) {
	tests := map[string]datagram{
		"public sender": dg(notify(testSerial, "x", "C12"), "8.8.8.8"),
		"loopback":      dg(notify(testSerial, "x", "C12"), "127.0.0.1"),
		"ipv6":          dg(notify(testSerial, "x", "C12"), "2001:db8::1"),
		"other device":  dg(strings.Replace(notify(testSerial, "x", "C12"), "bambulab-com", "other", 1), "192.168.1.40"),
		"bad serial":    dg(notify("../../etc", "x", "C12"), "192.168.1.40"),
		"empty":         dg("", "192.168.1.40"),
		"oversized":     {data: make([]byte, maxDatagram+1), from: netip.MustParseAddr("192.168.1.40")},
	}
	for name, d := range tests {
		if _, ok := parseAnnouncement(d); ok {
			t.Errorf("%s accepted", name)
		}
	}
	// The sender, not the Location header, is the printer's address.
	f, ok := parseAnnouncement(dg(strings.Replace(notify(testSerial, "x", "C12"), "Location: 192.168.1.40", "Location: 203.0.113.9", 1), "192.168.1.40"))
	if !ok || f.Host != "192.168.1.40" {
		t.Errorf("host %q", f.Host)
	}
	// A control character in the name drops the name, not the printer.
	f, ok = parseAnnouncement(dg(notify(testSerial, "a\x01b", "C12"), "192.168.1.40"))
	if !ok || f.Name != "" {
		t.Errorf("%+v", f)
	}
}

func TestParseDatagramsDedupesAndSorts(t *testing.T) {
	got := parseDatagrams([]datagram{
		dg(notify("01S00C999999999", "zebra", "C11"), "192.168.1.5"),
		dg(notify(testSerial, "Alpha", "C12"), "192.168.1.40"),
		dg(notify(testSerial, "Alpha", "C12"), "192.168.1.41"), // later wins
		dg("garbage", "192.168.1.9"),
	})
	if len(got) != 2 || got[0].Name != "Alpha" || got[0].Host != "192.168.1.41" || got[1].Name != "zebra" {
		t.Errorf("%+v", got)
	}
	var many []datagram
	for i := 0; i < 200; i++ {
		many = append(many, dg(notify("01S00C"+strings.Repeat("0", 5)+string(rune('A'+i%26))+string(rune('a'+i/26)), "n", "C11"), "192.168.1.5"))
	}
	if n := len(parseDatagrams(many)); n > maxFound {
		t.Errorf("%d printers, limit %d", n, maxFound)
	}
}

func TestMSearch(t *testing.T) {
	m := string(mSearch(1990))
	if !strings.HasPrefix(m, "M-SEARCH * HTTP/1.1\r\n") || !strings.Contains(m, "239.255.255.250:1990") || !strings.Contains(m, ssdpTarget) || !strings.HasSuffix(m, "\r\n\r\n") {
		t.Errorf("%q", m)
	}
}

func TestSkipInterface(t *testing.T) {
	for n, want := range map[string]bool{"docker0": true, "veth12": true, "utun3": true, "en0": false, "eth0": false, "br-ab": true} {
		if skipInterface(n) != want {
			t.Errorf("%s", n)
		}
	}
}

func TestMulticastSourceStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { multicastSource(ctx, 30*time.Second); close(done) }()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the search did not stop when its context ended")
	}
}
