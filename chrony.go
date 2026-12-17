package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Status is everything the page shows, as served at /api/status.
type Status struct {
	// Time is chrony's idea of the time when the status was taken, in Unix
	// seconds: the system clock corrected by chrony's offset from it.
	Time     float64  `json:"time"`
	State    string   `json:"state"`
	Version  string   `json:"version"`
	Tracking Tracking `json:"tracking"`
	Sources  []Source `json:"sources"`
	Server   Server   `json:"server"`
	Clients  []Client `json:"clients"`
	// CantSynchronise is why chronyd last said it can't synchronise, while
	// it has no source selected, from its log.
	CantSynchronise string `json:"cantSynchronise,omitempty"`
	// Unresolved counts sources chronyd has no address for yet (DNS): they
	// aren't in Sources.
	Unresolved int       `json:"unresolved"`
	Taken      time.Time `json:"-"`
}

// Tracking is chronyc tracking. Offsets are in seconds, frequencies in ppm.
type Tracking struct {
	RefID   string  `json:"refId"`
	RefName string  `json:"refName"`
	Stratum int     `json:"stratum"`
	RefTime float64 `json:"refTime"`
	// Correction is how far the system clock is behind chrony's time
	// (negative when it's ahead).
	Correction        float64 `json:"correction"`
	LastOffset        float64 `json:"lastOffset"`
	RMSOffset         float64 `json:"rmsOffset"`
	Frequency         float64 `json:"frequency"`
	ResidualFrequency float64 `json:"residualFrequency"`
	Skew              float64 `json:"skew"`
	RootDelay         float64 `json:"rootDelay"`
	RootDispersion    float64 `json:"rootDispersion"`
	UpdateInterval    float64 `json:"updateInterval"`
	Leap              string  `json:"leap"`
}

// Source is a line of chronyc sources, with its sourcestats.
type Source struct {
	Mode    string `json:"mode"`
	State   string `json:"state"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Stratum int    `json:"stratum"`
	Poll    int    `json:"poll"`
	// Reach is the register of the last eight polls, newest in bit 0.
	Reach          int     `json:"reach"`
	LastRx         float64 `json:"lastRx"`
	Offset         float64 `json:"offset"`
	MeasuredOffset float64 `json:"measuredOffset"`
	Error          float64 `json:"error"`
	Samples        int     `json:"samples"`
	StdDev         float64 `json:"stdDev"`
	// NTS is whether the source is authenticated with NTS, Cookies how
	// many NTS cookies chrony holds for it, KeyLength its keys' length (0
	// until a key exchange succeeds), and NAKs the server's refusals.
	NTS       bool `json:"nts"`
	Cookies   int  `json:"cookies"`
	KeyLength int  `json:"keyLength"`
	NAKs      int  `json:"naks"`
	// Health (ok, warn or bad) and Why are how chronyd takes the source,
	// and if it doesn't, why not.
	Health string `json:"health"`
	Why    string `json:"why"`
}

// Server is chronyc serverstats.
type Server struct {
	NTPReceived   int64 `json:"ntpReceived"`
	NTPDropped    int64 `json:"ntpDropped"`
	NTSKEAccepted int64 `json:"ntsKeAccepted"`
	NTSKEDropped  int64 `json:"ntsKeDropped"`
	// Authenticated counts NTP requests authenticated with NTS (or a key).
	Authenticated int64 `json:"authenticated"`
}

// Client is a line of chronyc clients that has made NTP requests.
type Client struct {
	Address    string `json:"address"`
	NTPPackets int64  `json:"ntpPackets"`
	NTPDropped int64  `json:"ntpDropped"`
	// LastNTP is seconds since its last request.
	LastNTP int64 `json:"lastNtp"`
}

// The reference ID chrony reports while serving its own clock ("local").
const localRefID = "7F7F0101"

// Chrony reads chronyd's state with chronyc.
type Chrony struct {
	Chronyc string
	Version string
	// Log is chronyd's log, for why sources fail.
	Log chronydLog
}

func (c *Chrony) run(ctx context.Context, args ...string) ([][]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, c.Chronyc, append([]string{"-c"}, args...)...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("chronyc %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	r := csv.NewReader(bytes.NewReader(out))
	r.FieldsPerRecord = -1
	return r.ReadAll()
}

// runText runs chronyc for its human-readable output, for what -c doesn't
// label (ntpdata).
func (c *Chrony) runText(ctx context.Context, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, c.Chronyc, args...).Output()
	return string(out)
}

// Status queries chronyd.
func (c *Chrony) Status(ctx context.Context) (*Status, error) {
	s := &Status{Version: c.Version}

	rows, err := c.run(ctx, "-n", "tracking")
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("chronyc tracking: no output")
	}
	if s.Tracking, err = parseTracking(rows[0]); err != nil {
		return nil, err
	}
	s.Taken = time.Now()
	s.Time = unix(s.Taken) + s.Tracking.Correction
	s.State = state(s.Tracking)

	if rows, err = c.run(ctx, "-n", "sources"); err != nil {
		return nil, err
	}
	names, err := c.run(ctx, "-N", "sources")
	if err != nil {
		return nil, err
	}
	stats, err := c.run(ctx, "-n", "sourcestats")
	if err != nil {
		return nil, err
	}
	auth, err := c.run(ctx, "-n", "authdata")
	if err != nil {
		return nil, err
	}
	if s.Sources, err = parseSources(rows, names, stats, auth); err != nil {
		return nil, err
	}

	if rows, err = c.run(ctx, "serverstats"); err != nil {
		return nil, err
	}
	if len(rows) > 0 {
		s.Server = parseServer(rows[0])
	}

	if rows, err = c.run(ctx, "-n", "clients"); err != nil {
		return nil, err
	}
	s.Clients = parseClients(rows)

	// What follows only explains: chronyd too old for selectdata, or a log
	// not there, explains less.
	if rows, err = c.run(ctx, "activity"); err == nil && len(rows) > 0 {
		s.Unresolved = int((&fields{rec: rows[0]}).int(4))
	}
	sel, _ := c.run(ctx, "-N", "selectdata")
	c.diagnose(ctx, s, sel)
	return s, nil
}

// diagnose fills in each source's Health and Why, and CantSynchronise.
func (c *Chrony) diagnose(ctx context.Context, s *Status, sel [][]string) {
	var log *string
	f := facts{
		Selection:    map[string]string{},
		OwnClock:     s.State == "local",
		LocalStratum: s.Tracking.Stratum,
		RefIDs: func(addr string) (string, string) {
			return ntpdataRefIDs(c.runText(ctx, "-n", "ntpdata", addr))
		},
		Log: func() string {
			if log == nil {
				l := c.Log.read(ctx)
				log = &l
			}
			return *log
		},
	}
	for _, rec := range sel {
		if len(rec) > 1 {
			f.Selection[normName(rec[1])] = rec[0]
		}
	}
	selected := false
	for i := range s.Sources {
		s.Sources[i].Health, s.Sources[i].Why = diagnose(s.Sources[i], f)
		selected = selected || s.Sources[i].State == "*"
	}
	if !selected && s.State != "local" {
		s.CantSynchronise = cantSynchronise(f.log())
	}
}

func state(t Tracking) string {
	switch {
	case t.Leap == "Not synchronised":
		return "unsynchronised"
	case t.RefID == localRefID:
		return "local"
	default:
		return "synchronised"
	}
}

func unix(t time.Time) float64 {
	return float64(t.UnixNano()) / 1e9
}

// fields parses a CSV record's fields by position, remembering the first
// error.
type fields struct {
	rec []string
	err error
}

func (f *fields) str(i int) string {
	if i >= len(f.rec) {
		if f.err == nil {
			f.err = fmt.Errorf("field %d missing from %q", i, strings.Join(f.rec, ","))
		}
		return ""
	}
	return f.rec[i]
}

func (f *fields) float(i int) float64 {
	s := f.str(i)
	if f.err != nil {
		return 0
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		f.err = fmt.Errorf("field %d: %w", i, err)
	}
	return v
}

func (f *fields) int(i int) int64 {
	s := f.str(i)
	if f.err != nil {
		return 0
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		f.err = fmt.Errorf("field %d: %w", i, err)
	}
	return v
}

func parseTracking(rec []string) (Tracking, error) {
	f := &fields{rec: rec}
	t := Tracking{
		RefID:             f.str(0),
		RefName:           f.str(1),
		Stratum:           int(f.int(2)),
		RefTime:           f.float(3),
		Correction:        f.float(4),
		LastOffset:        f.float(5),
		RMSOffset:         f.float(6),
		Frequency:         f.float(7),
		ResidualFrequency: f.float(8),
		Skew:              f.float(9),
		RootDelay:         f.float(10),
		RootDispersion:    f.float(11),
		UpdateInterval:    f.float(12),
		Leap:              f.str(13),
	}
	if f.err != nil {
		return t, fmt.Errorf("chronyc tracking: %w", f.err)
	}
	return t, nil
}

// parseSources joins chronyc sources by address (-n), by configured name
// (-N), which list the sources in the same order, and sourcestats and
// authdata by address.
func parseSources(rows, names, stats, auth [][]string) ([]Source, error) {
	type stat struct {
		samples int
		stdDev  float64
	}
	byAddr := map[string]stat{}
	for _, rec := range stats {
		f := &fields{rec: rec}
		st := stat{samples: int(f.int(1)), stdDev: f.float(7)}
		if f.err != nil {
			return nil, fmt.Errorf("chronyc sourcestats: %w", f.err)
		}
		byAddr[f.str(0)] = st
	}
	type authn struct {
		nts                      bool
		keyLength, naks, cookies int
	}
	authByAddr := map[string]authn{}
	for _, rec := range auth {
		f := &fields{rec: rec}
		a := authn{nts: f.str(1) == "NTS", keyLength: int(f.int(4)), naks: int(f.int(7)), cookies: int(f.int(8))}
		if f.err != nil {
			return nil, fmt.Errorf("chronyc authdata: %w", f.err)
		}
		authByAddr[f.str(0)] = a
	}

	sources := make([]Source, 0, len(rows))
	for i, rec := range rows {
		f := &fields{rec: rec}
		src := Source{
			Mode:           f.str(0),
			State:          f.str(1),
			Address:        f.str(2),
			Stratum:        int(f.int(3)),
			Poll:           int(f.int(4)),
			LastRx:         f.float(6),
			Offset:         f.float(7),
			MeasuredOffset: f.float(8),
			Error:          f.float(9),
		}
		reach, err := strconv.ParseInt(f.str(5), 8, 64)
		if f.err == nil && err != nil {
			f.err = fmt.Errorf("field 5: %w", err)
		}
		if f.err != nil {
			return nil, fmt.Errorf("chronyc sources: %w", f.err)
		}
		src.Reach = int(reach)
		src.Name = src.Address
		if i < len(names) && len(names[i]) > 2 {
			src.Name = names[i][2]
		}
		if st, ok := byAddr[src.Address]; ok {
			src.Samples, src.StdDev = st.samples, st.stdDev
		}
		if a, ok := authByAddr[src.Address]; ok {
			src.NTS, src.Cookies, src.KeyLength, src.NAKs = a.nts, a.cookies, a.keyLength, a.naks
		}
		sources = append(sources, src)
	}
	return sources, nil
}

func parseServer(rec []string) Server {
	f := &fields{rec: rec}
	return Server{
		NTPReceived:   f.int(0),
		NTPDropped:    f.int(1),
		NTSKEAccepted: f.int(5),
		NTSKEDropped:  f.int(6),
		Authenticated: f.int(7),
	}
}

func parseClients(rows [][]string) []Client {
	clients := []Client{}
	for _, rec := range rows {
		f := &fields{rec: rec}
		c := Client{
			Address:    f.str(0),
			NTPPackets: f.int(1),
			NTPDropped: f.int(2),
			LastNTP:    f.int(5),
		}
		// Command clients are listed too; only NTP clients matter here.
		if f.err != nil || c.NTPPackets == 0 {
			continue
		}
		clients = append(clients, c)
	}
	return clients
}
