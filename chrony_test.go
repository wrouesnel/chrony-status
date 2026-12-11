package main

import (
	"encoding/csv"
	"net"
	"strings"
	"testing"
)

func records(t *testing.T, s string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(s))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestParseTracking(t *testing.T) {
	rows := records(t, "A01E8B0B,160.30.139.11,3,1793563527.286741112,-0.000841781,0.001164266,0.001724571,6.013,2.513,16.409,0.004041232,0.001401501,64.8,Normal\n")
	tr, err := parseTracking(rows[0])
	if err != nil {
		t.Fatal(err)
	}
	if tr.RefName != "160.30.139.11" || tr.Stratum != 3 || tr.Correction != -0.000841781 ||
		tr.RootDelay != 0.004041232 || tr.UpdateInterval != 64.8 || tr.Leap != "Normal" {
		t.Errorf("parsed %+v", tr)
	}
	if got := state(tr); got != "synchronised" {
		t.Errorf("state %q", got)
	}
}

func TestState(t *testing.T) {
	for _, c := range []struct {
		tr   Tracking
		want string
	}{
		{Tracking{RefID: localRefID, Leap: "Normal"}, "local"},
		{Tracking{RefID: "00000000", Leap: "Not synchronised"}, "unsynchronised"},
	} {
		if got := state(c.tr); got != c.want {
			t.Errorf("state(%+v) = %q, want %q", c.tr, got, c.want)
		}
	}
}

func TestParseTrackingShort(t *testing.T) {
	if _, err := parseTracking([]string{"A01E8B0B", "x"}); err == nil {
		t.Error("parsed a short record")
	}
}

func TestParseSources(t *testing.T) {
	rows := records(t, "^,*,160.30.139.11,2,6,377,34,0.000068,0.000433,0.002470\n^,?,13.55.50.68,3,6,1,32,0.1,0.2,0.3\n")
	names := records(t, "^,*,2.pool.ntp.org,2,6,377,34,0.000068,0.000433,0.002470\n^,?,ntp.ubuntu.com,3,6,1,32,0.1,0.2,0.3\n")
	stats := records(t, "160.30.139.11,6,5,324,-2.131,202.868,0.000965004,0.006390158\n")
	auth := records(t, "160.30.139.11,NTS,1,15,256,33,0,0,8,64\n13.55.50.68,-,0,0,0,4294967295,0,0,0,0\n")
	sources, err := parseSources(rows, names, stats, auth)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 2 {
		t.Fatalf("%d sources", len(sources))
	}
	s := sources[0]
	if s.State != "*" || s.Name != "2.pool.ntp.org" || s.Address != "160.30.139.11" ||
		s.Reach != 0o377 || s.Samples != 6 || s.StdDev != 0.006390158 || !s.NTS || s.Cookies != 8 {
		t.Errorf("parsed %+v", s)
	}
	if sources[1].Reach != 1 || sources[1].Samples != 0 || sources[1].Name != "ntp.ubuntu.com" || sources[1].NTS {
		t.Errorf("parsed %+v", sources[1])
	}
}

func TestParseClients(t *testing.T) {
	rows := records(t, "192.168.16.10,6,0,6,127,73,0,0,127,4294967295\n127.0.0.1,0,0,127,127,4294967295,4,0,6,2\n")
	clients := parseClients(rows)
	if len(clients) != 1 || clients[0].Address != "192.168.16.10" || clients[0].NTPPackets != 6 || clients[0].LastNTP != 73 {
		t.Errorf("parsed %+v", clients)
	}
}

func TestParseServer(t *testing.T) {
	rows := records(t, "6,1,119,0,0,3,0,2,0,0,0,0,6,6,0,0,0\n")
	if s := parseServer(rows[0]); s.NTPReceived != 6 || s.NTPDropped != 1 || s.NTSKEAccepted != 3 || s.Authenticated != 2 {
		t.Errorf("parsed %+v", s)
	}
}

func TestReachable(t *testing.T) {
	var addrs []net.Addr
	for _, c := range []string{"127.0.0.1/8", "::1/128", "fe80::1/64", "169.254.3.4/16", "2001:db8::5/64", "192.168.16.2/24", "10.88.0.4/16"} {
		ip, n, err := net.ParseCIDR(c)
		if err != nil {
			t.Fatal(err)
		}
		n.IP = ip
		addrs = append(addrs, n)
	}
	got := strings.Join(reachable(addrs), " ")
	if want := "192.168.16.2 10.88.0.4 2001:db8::5"; got != want {
		t.Errorf("reachable = %q, want %q", got, want)
	}
	if got := splitList(" 192.168.16.2, ,fd00::5 "); strings.Join(got, " ") != "192.168.16.2 fd00::5" {
		t.Errorf("splitList = %q", got)
	}
}
