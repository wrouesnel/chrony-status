package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ntsRetry gives NTS sources chronyd has no keys for a fresh start once
// their key exchange would work. After a key exchange fails at TLS (a
// certificate not trusted yet, or not valid yet as the clock was wrong at
// boot, or an exchange broken off as the server restarted), chronyd waits
// 2^10 seconds before it tries again, doubling to 2^19 (6 days), and forgets
// the wait only once an exchange succeeds or the source is made again.
//
// It can make again only sources in a sourcedir it may write: reloading the
// directory without a source removes it, and with it again adds it as a new
// source, with none of the old one's wait. (chronyc delete alone isn't
// enough: a reload adds only what the files gained since they were last
// read.)
type ntsRetry struct {
	chrony *Chrony
	dir    string
}

func (r *ntsRetry) run(ctx context.Context, st *statusCache, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s, err := st.get()
		if err != nil {
			continue
		}
		if err := r.retry(ctx, s); err != nil && ctx.Err() == nil {
			log.Printf("NTS retry: %v", err)
		}
	}
}

// retry makes again the stuck sources whose key exchange works now.
func (r *ntsRetry) retry(ctx context.Context, s *Status) error {
	var ready []string
	for _, src := range stuckSources(s.Sources) {
		if err := probeKE(ctx, src.Name, src.Address); err != nil {
			continue
		}
		log.Printf("NTS key exchange with %s (%s) works now: making it chronyd's source again, without its wait", src.Name, src.Address)
		ready = append(ready, src.Name)
	}
	if len(ready) == 0 {
		return nil
	}
	return r.readd(ctx, ready)
}

// stuckSources are the NTS sources chronyd has no keys for: not reached,
// with no key exchange done.
func stuckSources(sources []Source) []Source {
	var out []Source
	for _, src := range sources {
		if src.NTS && src.Reach == 0 && src.KeyLength == 0 && src.Name != src.Address {
			out = append(out, src)
		}
	}
	return out
}

// readd makes sources chronyd's afresh, by the names their server lines
// in the sourcedir give: written without them, reloaded, and written as
// they were, reloaded again.
func (r *ntsRetry) readd(ctx context.Context, names []string) error {
	drop := map[string]bool{}
	for _, n := range names {
		drop[normName(n)] = true
	}
	files, err := filepath.Glob(filepath.Join(r.dir, "*.sources"))
	if err != nil {
		return err
	}
	type file struct {
		path          string
		full, without []byte
	}
	var changed []file
	for _, path := range files {
		full, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		without := withoutServers(string(full), drop)
		if without != string(full) {
			changed = append(changed, file{path, full, []byte(without)})
		}
	}
	if len(changed) == 0 {
		return fmt.Errorf("none of %s in %s's *.sources", strings.Join(names, ", "), r.dir)
	}
	var errs []error
	for _, f := range changed {
		errs = append(errs, writeAtomic(f.path, f.without))
	}
	if err := errors.Join(errs...); err == nil {
		_, err = r.chrony.run(ctx, "reload", "sources")
		errs = append(errs, err)
	}
	// Written as they were, whatever happened.
	for _, f := range changed {
		errs = append(errs, writeAtomic(f.path, f.full))
	}
	_, err = r.chrony.run(ctx, "reload", "sources")
	return errors.Join(append(errs, err)...)
}

// withoutServers is a sources file without the server lines for names.
func withoutServers(data string, names map[string]bool) string {
	lines := strings.SplitAfter(data, "\n")
	out := lines[:0]
	for _, l := range lines {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "server" && names[normName(f[1])] {
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "")
}

// writeAtomic writes a file by renaming another over it, so chronyd never
// reads half of one. chronyd reads only *.sources, not the one written.
func writeAtomic(path string, data []byte) error {
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	tmp := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".tmp")
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
