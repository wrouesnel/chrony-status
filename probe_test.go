package main

import (
	"context"
	"encoding/binary"
	"net"
	"strings"
	"testing"
	"time"
)

// fakeNTP answers one query on a local UDP port as a server at stratum 2,
// its clock offset by skew, or with a kiss-o'-death code.
func fakeNTP(t *testing.T, skew time.Duration, kiss string, leap byte) string {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := conn.ReadFrom(buf)
			if err != nil || n < 48 {
				return
			}
			resp := make([]byte, 48)
			resp[0] = leap<<6 | 0x20 | 4 // version 4, mode 4 (server)
			resp[1] = 2
			copy(resp[12:16], net.IPv4(192, 0, 2, 1).To4())
			if kiss != "" {
				resp[1] = 0
				copy(resp[12:16], kiss)
			}
			copy(resp[24:32], buf[40:48]) // origin: the client's transmit
			now := time.Now().Add(skew)
			binary.BigEndian.PutUint64(resp[32:], toNTP(now))
			binary.BigEndian.PutUint64(resp[40:], toNTP(now))
			_, _ = conn.WriteTo(resp, from)
		}
	}()
	return conn.LocalAddr().String()
}

func TestQueryNTP(t *testing.T) {
	addr := fakeNTP(t, 2*time.Second, "", 0)
	r, err := queryNTP(context.Background(), addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if r.Stratum != 2 || r.RefID != "192.0.2.1" || r.Leap != 0 {
		t.Errorf("%+v", r)
	}
	if d := r.Offset - 2*time.Second; d < -50*time.Millisecond || d > 50*time.Millisecond {
		t.Errorf("offset %s, want about 2s", r.Offset)
	}
	if r.Delay < 0 || r.Delay > 100*time.Millisecond {
		t.Errorf("delay %s", r.Delay)
	}
}

func TestQueryNTPKiss(t *testing.T) {
	r, err := queryNTP(context.Background(), fakeNTP(t, 0, "RATE", 3), time.Second)
	if err != nil || r.Kiss != "RATE" {
		t.Errorf("%+v, %v", r, err)
	}
}

func TestQueryNTPNoAnswer(t *testing.T) {
	// A port nothing answers on.
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := conn.LocalAddr().String()
	conn.Close()
	if _, err := queryNTP(context.Background(), addr, 300*time.Millisecond); err == nil {
		t.Error("an answer from nothing")
	}
}

func TestNTPTimestamps(t *testing.T) {
	now := time.Now()
	if d := fromNTP(toNTP(now)).Sub(now); d < -time.Microsecond || d > time.Microsecond {
		t.Errorf("round trip off by %s", d)
	}
}

func TestProbe(t *testing.T) {
	var out strings.Builder
	if !probe(context.Background(), &out, fakeNTP(t, 0, "", 0), false, 1, time.Second) {
		t.Errorf("probe failed: %s", out.String())
	}
	out.Reset()
	if probe(context.Background(), &out, fakeNTP(t, 0, "", 3), false, 1, time.Second) || !strings.Contains(out.String(), "NOT synchronised") {
		t.Errorf("an unsynchronised server passed: %s", out.String())
	}
}
