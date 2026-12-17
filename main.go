// chrony-status serves a status page for the chronyd beside it: the current
// time, as chrony has it, and chrony's tracking, sources and clients.
package main

import (
	"context"
	"crypto/tls"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web
var webFiles embed.FS

func main() {
	if len(os.Args) > 1 && os.Args[1] == "probe" {
		os.Exit(probeMain(os.Args[2:], os.Stdout))
	}
	httpAddr := flag.String("http", ":80", "address for plain HTTP; with a certificate, it redirects to HTTPS")
	httpsAddr := flag.String("https", ":443", "address for HTTPS, when given a certificate")
	certFile := flag.String("cert", os.Getenv("TLS_CERT"), "TLS certificate (PEM, with chain), reloaded when it changes ($TLS_CERT)")
	keyFile := flag.String("key", os.Getenv("TLS_KEY"), "TLS key (PEM) ($TLS_KEY)")
	chronyc := flag.String("chronyc", "chronyc", "chronyc to query chronyd with")
	interval := flag.Duration("interval", 5*time.Second, "how often to query chronyd")
	journalUnit := flag.String("journal-unit", "", "chronyd's systemd unit, to read its log from the journal for why sources fail (as chrony.service)")
	logFile := flag.String("chronyd-log", "", "the file chronyd logs to (chronyd -l), to read for why sources fail")
	retryDir := flag.String("nts-retry-dir", "", "a sourcedir of chronyd's this may rewrite, to give its NTS sources a fresh start once their key exchange would work, past chronyd's wait of up to 6 days")
	retryInterval := flag.Duration("nts-retry-interval", 2*time.Minute, "how often to look for NTS sources to give a fresh start")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "usage: chrony-status [flags]\n       chrony-status probe [-nts] SERVER (probe -h for its flags)\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	chrony := &Chrony{Chronyc: *chronyc, Version: version(), Log: chronydLog{JournalUnit: *journalUnit, File: *logFile}}
	st := &statusCache{chrony: chrony}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go st.run(ctx, *interval)
	if *retryDir != "" {
		go (&ntsRetry{chrony: chrony, dir: *retryDir}).run(ctx, st, *retryInterval)
	}

	handler := secure(routes(st))
	var servers []*http.Server
	if *certFile != "" {
		certs := &certLoader{certFile: *certFile, keyFile: *keyFile}
		if _, err := certs.get(); err != nil {
			log.Fatal(err)
		}
		servers = append(servers,
			&http.Server{
				Addr:      *httpsAddr,
				Handler:   handler,
				TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: certs.getCertificate},
			},
			&http.Server{Addr: *httpAddr, Handler: http.HandlerFunc(redirect)},
		)
	} else {
		servers = append(servers, &http.Server{Addr: *httpAddr, Handler: handler})
	}

	errs := make(chan error, len(servers))
	for _, srv := range servers {
		srv.ReadHeaderTimeout = 10 * time.Second
		srv.IdleTimeout = 2 * time.Minute
		go func() {
			var err error
			if srv.TLSConfig != nil {
				log.Printf("serving HTTPS on %s", srv.Addr)
				err = srv.ListenAndServeTLS("", "")
			} else {
				log.Printf("serving HTTP on %s", srv.Addr)
				err = srv.ListenAndServe()
			}
			errs <- err
		}()
	}

	select {
	case err := <-errs:
		log.Fatal(err)
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, srv := range servers {
		srv.Shutdown(shutdown)
	}
}

func version() string {
	out, err := exec.Command("chronyd", "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func routes(st *statusCache) http.Handler {
	static, err := fs.Sub(webFiles, "web")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		s, err := st.get()
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, s)
	})
	// The page samples this to find its own clock's offset, so it answers
	// straight away, from the correction last read from chronyd.
	mux.HandleFunc("GET /api/time", func(w http.ResponseWriter, r *http.Request) {
		correction, ok := st.correction()
		writeJSON(w, http.StatusOK, map[string]any{"time": unix(time.Now()) + correction, "known": ok})
	})
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

func redirect(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	http.Redirect(w, r, "https://"+host+r.URL.RequestURI(), http.StatusMovedPermanently)
}

// statusCache queries chronyd every interval, so page loads don't each run
// chronyc.
type statusCache struct {
	chrony *Chrony
	mu     sync.Mutex
	status *Status
	err    error
}

func (c *statusCache) run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s, err := c.chrony.Status(ctx)
		if err != nil && ctx.Err() == nil {
			log.Print(err)
		}
		c.mu.Lock()
		if err == nil {
			c.status = s
		}
		c.err = err
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (c *statusCache) get() (*Status, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status == nil {
		if c.err != nil {
			return nil, c.err
		}
		return nil, errors.New("chronyd hasn't answered yet")
	}
	return c.status, nil
}

func (c *statusCache) correction() (float64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status == nil {
		return 0, false
	}
	return c.status.Tracking.Correction, true
}

// certLoader serves a certificate from files, reloading them when either
// changes, so renewals need no restart.
type certLoader struct {
	certFile, keyFile string
	mu                sync.Mutex
	cert              *tls.Certificate
	certMod, keyMod   time.Time
}

func (l *certLoader) getCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return l.get()
}

func (l *certLoader) get() (*tls.Certificate, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	certInfo, err := os.Stat(l.certFile)
	if err != nil {
		return l.stale(err)
	}
	keyInfo, err := os.Stat(l.keyFile)
	if err != nil {
		return l.stale(err)
	}
	if l.cert != nil && certInfo.ModTime().Equal(l.certMod) && keyInfo.ModTime().Equal(l.keyMod) {
		return l.cert, nil
	}
	cert, err := tls.LoadX509KeyPair(l.certFile, l.keyFile)
	if err != nil {
		// Mid-renewal the pair may not match yet; keep the old one.
		return l.stale(err)
	}
	if l.cert != nil {
		log.Print("reloaded the TLS certificate")
	}
	l.cert, l.certMod, l.keyMod = &cert, certInfo.ModTime(), keyInfo.ModTime()
	return l.cert, nil
}

func (l *certLoader) stale(err error) (*tls.Certificate, error) {
	if l.cert != nil {
		log.Printf("keeping the TLS certificate: %v", err)
		return l.cert, nil
	}
	return nil, err
}
