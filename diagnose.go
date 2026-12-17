package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Health is how a source, or chronyd, is doing: the page's ok, warn and bad.
const (
	healthOK   = "ok"
	healthWarn = "warn"
	healthBad  = "bad"
)

// logTail is how much of chronyd's log is read for its key exchanges'
// failures and why it can't synchronise.
const (
	logTailBytes = 64 << 10
	logTailLines = "300"
)

// chronydLog reads chronyd's recent log: from the journal, by its unit, or
// from the file chronyd logs to (chronyd -l). With neither, there's none,
// and the diagnosis goes without it.
type chronydLog struct {
	JournalUnit string
	File        string
}

func (l chronydLog) read(ctx context.Context) string {
	switch {
	case l.JournalUnit != "":
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "journalctl", "-u", l.JournalUnit, "-n", logTailLines, "-o", "cat", "--no-pager").Output()
		if err != nil {
			return ""
		}
		return string(out)
	case l.File != "":
		f, err := os.Open(l.File)
		if err != nil {
			return ""
		}
		defer f.Close()
		if info, err := f.Stat(); err == nil && info.Size() > logTailBytes {
			if _, err := f.Seek(-logTailBytes, io.SeekEnd); err != nil {
				return ""
			}
		}
		b, _ := io.ReadAll(f)
		return string(b)
	}
	return ""
}

// facts are what chronyd says beyond its sources, for their diagnosis.
type facts struct {
	// Selection is each source's state in chronyd's selection (chronyc
	// selectdata), by its name: as W, selectable but waiting for a
	// required source.
	Selection map[string]string
	// RefIDs are a source's own reference, and this server's address as a
	// reference ID (chronyc ntpdata): a source whose reference is this
	// server follows it.
	RefIDs func(addr string) (refID, localRefID string)
	// Log is chronyd's recent log, read only if wanted.
	Log func() string
	// OwnClock says this server serves its own clock, at LocalStratum: in
	// orphan mode, it leads its group.
	OwnClock     bool
	LocalStratum int
}

// diagnose says how chronyd takes a source, and if it doesn't, why not, in
// the order one would check.
//
//nolint:cyclop // one case each
func diagnose(src Source, f facts) (health, why string) {
	switch f.Selection[normName(src.Name)] {
	case "W":
		if !src.NTS {
			return healthWarn, "answering, but waits for an NTS source: with authselectmode mix (chrony's default), every NTS source is required while there are plain ones too, and none is usable"
		}
		return healthWarn, "selectable, but waits for a required source to be usable"
	case "w":
		return healthWarn, "starting: waits for the other sources' first samples"
	}
	switch src.State {
	case "*":
		return healthOK, "selected"
	case "+":
		return healthOK, "combined with the selected source"
	case "-":
		return healthOK, "usable, but not combined with the selected source"
	case "x":
		return healthBad, "a falseticker: its time disagrees with the other sources'"
	case "~":
		return healthWarn, "its time varies too much to use"
	}
	if src.Reach == 0 {
		if src.NTS {
			if why, certificate := keFailure(f.log(), src.Name, src.Address); why != "" {
				if certificate {
					return healthBad, "NTS key exchange (TCP 4460) failing: " + why
				}
				return healthWarn, "NTS key exchange (TCP 4460) " + why
			}
			if src.KeyLength == 0 {
				return healthBad, "unreachable: no NTS key exchange yet (TCP 4460), and no NTP answer (UDP 123)"
			}
		}
		return healthBad, "unreachable: no NTP answer (UDP 123)"
	}
	if f.RefIDs != nil {
		ref, local := f.RefIDs(src.Address)
		if ref != "" && strings.EqualFold(ref, local) {
			return healthOK, "follows this server, so it can't be this one's source too"
		}
		// In orphan mode, a group with no upstream follows the member with
		// the lowest reference ID, which ignores the others at its stratum:
		// they still give its local reference.
		if f.OwnClock && strings.EqualFold(ref, localRefID) && src.Stratum == f.LocalStratum {
			return healthOK, "follows this server, so it can't be this one's source too (orphan mode: this one leads the group)"
		}
	}
	if src.Stratum == 0 {
		return healthWarn, "reachable, but not synchronised itself (as in orphan mode's first minutes)"
	}
	if src.NTS && src.NAKs > 0 && src.Cookies == 0 {
		return healthBad, "it refuses this server's NTS cookies (NAK), as after its NTS keys changed"
	}
	switch f.Selection[normName(src.Name)] {
	case "N":
		return healthOK, "not selectable: configured noselect"
	case "M":
		return healthWarn, "reachable, but has too few samples yet"
	case "d":
		return healthWarn, "reachable, but its root distance is over maxdistance"
	case "S":
		return healthWarn, "reachable, but its samples are older than the other sources'"
	case "T":
		return healthWarn, "reachable, but doesn't agree with the trusted sources"
	}
	return healthWarn, "reachable, but chronyd doesn't use it: see chronyc ntpdata " + src.Address
}

func (f facts) log() string {
	if f.Log == nil {
		return ""
	}
	return f.Log()
}

// normName is a host name as compared: lower case, without a final dot.
func normName(name string) string { return strings.ToLower(strings.TrimSuffix(name, ".")) }

// ntpdataRefIDs are a source's reference ID, and this server's address as
// one, from chronyc ntpdata: "Reference ID    : C0A84D0B ()" and
// "Local address   : 192.168.77.11 (C0A84D0B)".
func ntpdataRefIDs(out string) (string, string) {
	var ref, local string
	for _, l := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "Reference ID":
			ref, _, _ = strings.Cut(v, " ")
		case "Local address":
			if _, hex, ok := strings.Cut(v, "("); ok {
				local = strings.TrimSuffix(hex, ")")
			}
		}
	}
	return ref, local
}

// sinceStart is the part of chronyd's log since it last started: what an
// earlier chronyd logged, as a key exchange which failed before its
// configuration changed, is no more.
func sinceStart(log string) string {
	if i := strings.LastIndex(log, "chronyd version"); i >= 0 {
		return log[i:]
	}
	return log
}

// keFailure is the last NTS key exchange failure the running chronyd logged
// for a server, by its address or name: what it means, and whether it is the
// server's certificate (which only its operator, or this server's trusted
// CAs, can put right), or the exchange broken off or refused (which chronyd
// tries again).
func keFailure(log, name, addr string) (why string, certificate bool) {
	var last string
	for _, l := range strings.Split(sinceStart(log), "\n") {
		if !strings.Contains(l, "TLS handshake with") && !strings.Contains(l, "NTS-KE") {
			continue
		}
		if strings.Contains(l, addr+":") || strings.Contains(l, "("+name+")") || strings.Contains(l, name+":") {
			last = l
		}
	}
	if last == "" {
		return "", false
	}
	if !strings.Contains(last, "TLS handshake with") {
		// "Could not receive NTS-KE message", "Could not connect": as when
		// the server's chronyd restarted mid-exchange, or isn't up.
		return "broken off, or not answered: chronyd tries again (is the server up, and TCP 4460 open?)", false
	}
	var reasons []string
	if strings.Contains(last, "issuer is unknown") || strings.Contains(last, "NOT trusted") && !strings.Contains(last, "does not match") {
		reasons = append(reasons, "its certificate's CA isn't one this server trusts")
	}
	if strings.Contains(last, "does not match") {
		reasons = append(reasons, "its certificate doesn't name "+name)
	}
	if strings.Contains(last, "expired") || strings.Contains(last, "not yet activated") {
		reasons = append(reasons, "its certificate is out of date, or this server's clock is wrong")
	}
	if len(reasons) == 0 {
		_, msg, _ := strings.Cut(last, "failed")
		reasons = append(reasons, strings.TrimSpace(strings.TrimLeft(msg, " :")))
	}
	return strings.Join(reasons, "; "), true
}

// cantSynchronise is why chronyd last said it can't synchronise, since it
// started, unless it has selected a source since: as "no selectable
// sources".
func cantSynchronise(log string) string {
	const msg = "Can't synchronise: "
	var why string
	for _, l := range strings.Split(sinceStart(log), "\n") {
		if _, after, ok := strings.Cut(l, msg); ok {
			why = strings.TrimSpace(after)
		} else if strings.Contains(l, "Selected source") {
			why = ""
		}
	}
	return why
}
