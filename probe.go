package main

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

// ntpEpochOffset is the seconds from NTP's epoch (1900) to Unix's (1970).
const ntpEpochOffset = 2208988800

// ntsKEPort is NTS's key exchange.
const ntsKEPort = 4460

const keProbeTimeout = 10 * time.Second

var (
	errBadAnswer  = errors.New("not an answer to the query")
	errShortReply = errors.New("too short for NTP")
)

// probeMain is chrony-status probe: it queries a time server as a client
// would, NTP on UDP 123 from a port of its own (chronyd's isn't touched),
// and with -nts, NTS's key exchange on TCP 4460, its certificate checked as
// chronyd checks it. It exits 1 unless a query was answered with usable
// time and the key exchange, if tried, worked.
func probeMain(args []string, out io.Writer) int {
	fs := flag.NewFlagSet("chrony-status probe", flag.ContinueOnError)
	fs.SetOutput(out)
	nts := fs.Bool("nts", false, "also try its NTS key exchange (TCP 4460): its certificate against the system's CAs, and its name")
	count := fs.Int("count", 4, "how many NTP queries")
	timeout := fs.Duration("timeout", 3*time.Second, "how long to wait for each answer")
	fs.Usage = func() {
		fmt.Fprintln(out, "usage: chrony-status probe [-nts] [-count N] [-timeout D] SERVER[:PORT]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if !probe(ctx, out, fs.Arg(0), *nts, *count, *timeout) {
		return 1
	}
	return 0
}

func probe(ctx context.Context, out io.Writer, server string, nts bool, count int, timeout time.Duration) bool {
	host, port := server, "123"
	if h, p, err := net.SplitHostPort(server); err == nil {
		host, port = h, p
	}
	addr := net.JoinHostPort(host, port)
	ok := true
	if nts {
		if err := probeKE(ctx, host, host); err != nil {
			fmt.Fprintf(out, "NTS key exchange %s:%d: FAILED: %v\n", host, ntsKEPort, err)
			ok = false
		} else {
			fmt.Fprintf(out, "NTS key exchange %s:%d: ok (its certificate trusted, and names %s)\n", host, ntsKEPort, host)
		}
	}
	good := 0
	for i := 0; i < count; i++ {
		r, err := queryNTP(ctx, addr, timeout)
		switch {
		case err != nil:
			fmt.Fprintf(out, "NTP %s: %v\n", addr, err)
		case r.Kiss != "":
			fmt.Fprintf(out, "NTP %s: refused: kiss-o'-death %q\n", addr, r.Kiss)
		case r.Leap == 3 || r.Stratum == 0:
			fmt.Fprintf(out, "NTP %s: answers, but NOT synchronised: it has no time to give (delay %.6fs)\n", addr, r.Delay.Seconds())
		default:
			good++
			fmt.Fprintf(out, "NTP %s: stratum %d, reference %s, offset %+.6fs, delay %.6fs, synchronised\n",
				addr, r.Stratum, r.RefID, r.Offset.Seconds(), r.Delay.Seconds())
		}
		if i < count-1 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(time.Second):
			}
		}
	}
	fmt.Fprintf(out, "%d of %d queries answered with usable time\n", good, count)
	return ok && good > 0
}

// probeKE tries an NTS key exchange's TLS handshake with a server, as
// chronyd's would: ALPN ntske/1, its certificate checked against the
// system's CAs and the name it's known by. Tests replace it.
var probeKE = func(ctx context.Context, name, addr string) error {
	d := tls.Dialer{
		NetDialer: &net.Dialer{Timeout: keProbeTimeout},
		Config:    &tls.Config{ServerName: name, NextProtos: []string{"ntske/1"}, MinVersion: tls.VersionTLS13},
	}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(addr, strconv.Itoa(ntsKEPort)))
	if err != nil {
		return err
	}
	return conn.Close()
}

// ntpReply is what a server's answer says.
type ntpReply struct {
	Leap    int
	Stratum int
	RefID   string
	Offset  time.Duration
	Delay   time.Duration
	// Kiss is a kiss-o'-death code (stratum 0): the server refusing.
	Kiss string
}

// queryNTP sends one NTP client query (version 4, mode 3) and reads its
// answer: the server's mode 4, its origin timestamp ours.
func queryNTP(ctx context.Context, addr string, timeout time.Duration) (ntpReply, error) {
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "udp", addr)
	if err != nil {
		return ntpReply{}, err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return ntpReply{}, err
	}
	req := make([]byte, 48)
	req[0] = 0x23 // leap 0, version 4, mode 3 (client)
	t1 := time.Now()
	binary.BigEndian.PutUint64(req[40:], toNTP(t1))
	if _, err := conn.Write(req); err != nil {
		return ntpReply{}, err
	}
	resp := make([]byte, 512)
	n, err := conn.Read(resp)
	t4 := time.Now()
	if err != nil {
		return ntpReply{}, fmt.Errorf("no answer in %s: %w", timeout, err)
	}
	return parseNTP(resp[:n], req[40:48], t1, t4)
}

// parseNTP reads a server's answer to the query whose transmit timestamp
// was sent at t1, received at t4.
func parseNTP(resp, origin []byte, t1, t4 time.Time) (ntpReply, error) {
	if len(resp) < 48 {
		return ntpReply{}, errShortReply
	}
	if resp[0]&0x07 != 4 || string(resp[24:32]) != string(origin) {
		return ntpReply{}, errBadAnswer
	}
	r := ntpReply{Leap: int(resp[0] >> 6), Stratum: int(resp[1])}
	ref := resp[12:16]
	switch r.Stratum {
	case 0:
		r.Kiss = printable(ref)
		return r, nil
	case 1:
		r.RefID = printable(ref)
	default:
		r.RefID = net.IP(ref).String()
	}
	t2 := fromNTP(binary.BigEndian.Uint64(resp[32:40]))
	t3 := fromNTP(binary.BigEndian.Uint64(resp[40:48]))
	r.Offset = (t2.Sub(t1) + t3.Sub(t4)) / 2
	r.Delay = t4.Sub(t1) - t3.Sub(t2)
	return r, nil
}

// printable is a reference ID's ASCII, as a stratum 1 server's source
// ("GPS") or a kiss code ("RATE").
func printable(b []byte) string {
	out := make([]byte, 0, len(b))
	for _, c := range b {
		if c >= 0x20 && c < 0x7f {
			out = append(out, c)
		}
	}
	return string(out)
}

// toNTP is a time as an NTP timestamp: seconds since 1900, and a fraction.
func toNTP(t time.Time) uint64 {
	secs := uint64(t.Unix() + ntpEpochOffset)
	frac := uint64(float64(t.Nanosecond()) / 1e9 * math.Exp2(32))
	return secs<<32 | frac
}

// fromNTP is an NTP timestamp as a time.
func fromNTP(v uint64) time.Time {
	secs := int64(v>>32) - ntpEpochOffset
	nanos := int64(float64(v&0xffffffff) / math.Exp2(32) * 1e9)
	return time.Unix(secs, nanos)
}
