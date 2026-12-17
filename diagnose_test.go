package main

import (
	"strings"
	"testing"
)

func TestNtpdataRefIDs(t *testing.T) {
	ref, local := ntpdataRefIDs("Remote address  : 192.168.77.12 (C0A84D0C)\nLocal address   : 192.168.77.11 (C0A84D0B)\nReference ID    : C0A84D0B ()\n")
	if ref != "C0A84D0B" || local != "C0A84D0B" {
		t.Errorf("ref %q, local %q", ref, local)
	}
}

func TestDiagnose(t *testing.T) {
	f := facts{
		OwnClock:     true,
		LocalStratum: 10,
		RefIDs: func(addr string) (string, string) {
			if addr == "192.0.2.2" {
				return "C0000263", "C0000263" // its reference is this server
			}
			return "7F7F0101", "C0000263"
		},
		Log: func() string {
			return "TLS handshake with 192.0.2.3:4460 (untrusted.example) failed : Error in the certificate verification. The certificate is NOT trusted. The certificate issuer is unknown.\n" +
				"TLS handshake with 192.0.2.4:4460 (misnamed.example) failed : Error in the certificate verification. The certificate is NOT trusted. The name in the certificate does not match the expected.\n"
		},
	}
	for _, c := range []struct {
		src    Source
		health string
		why    string
	}{
		{Source{Name: "sel.example", Address: "192.0.2.1", State: "*", Stratum: 10, Reach: 0o377, NTS: true, KeyLength: 128}, healthOK, "selected"},
		{Source{Name: "follower.example", Address: "192.0.2.2", State: "?", Stratum: 11, Reach: 0o377, NTS: true, KeyLength: 128}, healthOK, "follows this server"},
		{Source{Name: "untrusted.example", Address: "192.0.2.3", State: "?", NTS: true}, healthBad, "NTS key exchange (TCP 4460) failing: its certificate's CA isn't one this server trusts"},
		{Source{Name: "misnamed.example", Address: "192.0.2.4", State: "?", NTS: true}, healthBad, "NTS key exchange (TCP 4460) failing: its certificate doesn't name misnamed.example"},
		{Source{Name: "silent.example", Address: "192.0.2.5", State: "?", NTS: true}, healthBad, "unreachable: no NTS key exchange yet"},
		{Source{Name: "plain.example", Address: "192.0.2.8", State: "?"}, healthBad, "unreachable: no NTP answer (UDP 123)"},
		{Source{Name: "starting.example", Address: "192.0.2.6", State: "?", Reach: 1, NTS: true, KeyLength: 128}, healthWarn, "reachable, but not synchronised itself"},
		{Source{Name: "orphan.example", Address: "192.0.2.7", State: "?", Stratum: 10, Reach: 0o17, NTS: true, KeyLength: 128}, healthOK, "(orphan mode: this one leads the group)"},
		{Source{Name: "naks.example", Address: "192.0.2.9", State: "?", Stratum: 2, Reach: 0o17, NTS: true, KeyLength: 128, NAKs: 3}, healthBad, "refuses this server's NTS cookies"},
	} {
		health, why := diagnose(c.src, f)
		if health != c.health || !strings.Contains(why, c.why) {
			t.Errorf("%s: %s %q, want %s %q", c.src.Name, health, why, c.health, c.why)
		}
	}
}

func TestOrphanNotLeading(t *testing.T) {
	// A source on its own clock at the local stratum, while this server
	// isn't on its own: not a follower.
	f := facts{RefIDs: func(string) (string, string) { return "7F7F0101", "C0000263" }, LocalStratum: 10}
	if _, why := diagnose(Source{Name: "orphan.example", Address: "192.0.2.7", State: "?", Stratum: 10, Reach: 1}, f); strings.Contains(why, "follows") {
		t.Errorf("%q", why)
	}
}

func TestKEFailureSinceStart(t *testing.T) {
	// A failure an earlier chronyd logged is no more; the exchange broken
	// off is a warning, not the certificate's failure.
	log := "chronyd version 4.8 starting\n" +
		"TLS handshake with 192.0.2.3:4460 (peer.example) failed : The certificate is NOT trusted. The certificate issuer is unknown.\n" +
		"chronyd version 4.8 starting\n" +
		"Could not receive NTS-KE message from 192.0.2.3:4460 (peer.example) : The TLS connection was non-properly terminated.\n"
	why, certificate := keFailure(log, "peer.example", "192.0.2.3")
	if certificate || !strings.Contains(why, "broken off") {
		t.Errorf("%q, certificate %v", why, certificate)
	}
	if why, _ := keFailure("chronyd version 4.8 starting\n", "peer.example", "192.0.2.3"); why != "" {
		t.Errorf("no failure since chronyd started: %q", why)
	}
	f := facts{Log: func() string { return log }}
	if health, why := diagnose(Source{Name: "peer.example", Address: "192.0.2.3", State: "?", NTS: true}, f); health != healthWarn || !strings.HasPrefix(why, "NTS key exchange (TCP 4460) broken off") {
		t.Errorf("%s %q", health, why)
	}
}

func TestWaitsForRequired(t *testing.T) {
	f := facts{Selection: map[string]string{"dc1.example.internal": "W", "time2.example.internal": "N"}}
	if health, why := diagnose(Source{Name: "dc1.example.internal", Address: "192.0.2.20", State: "-", Stratum: 2, Reach: 0o377}, f); health != healthWarn || !strings.HasPrefix(why, "answering, but waits for an NTS source") {
		t.Errorf("%s %q", health, why)
	}
	log := "chronyd version 4.8 starting\nCan't synchronise: no required source in selectable sources\n"
	if got := cantSynchronise(log); got != "no required source in selectable sources" {
		t.Errorf("cantSynchronise: %q", got)
	}
	if got := cantSynchronise(log + "Selected source 192.0.2.20 (dc1.example.internal)\n"); got != "" {
		t.Errorf("after a source is selected: %q", got)
	}
}
