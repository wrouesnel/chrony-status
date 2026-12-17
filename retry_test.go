package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStuckSources(t *testing.T) {
	got := stuckSources([]Source{
		{Name: "stuck.example", Address: "192.0.2.1", NTS: true},
		{Name: "keyed.example", Address: "192.0.2.2", NTS: true, KeyLength: 128},
		{Name: "reached.example", Address: "192.0.2.3", NTS: true, Reach: 1},
		{Name: "plain.example", Address: "192.0.2.4"},
		{Name: "192.0.2.5", Address: "192.0.2.5", NTS: true}, // no name to check its certificate against
	})
	if len(got) != 1 || got[0].Name != "stuck.example" {
		t.Errorf("%+v", got)
	}
}

func TestRetry(t *testing.T) {
	// A fake chronyc which records each reload with the sources file as it
	// then was.
	dir := t.TempDir()
	sources := filepath.Join(dir, "nts.sources")
	full := "server stuck.example iburst nts\nserver keyed.example iburst nts\n"
	if err := os.WriteFile(sources, []byte(full), 0o644); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, "record")
	chronyc := filepath.Join(dir, "chronyc")
	script := "#!/bin/sh\necho \"$*\" >>" + record + "\ncat " + sources + " >>" + record + "\n"
	if err := os.WriteFile(chronyc, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func(orig func(context.Context, string, string) error) func() {
		return func() { probeKE = orig }
	}(probeKE))
	probeKE = func(_ context.Context, name, _ string) error {
		if name == "stuck.example" {
			return nil
		}
		return errors.New("still failing")
	}
	r := &ntsRetry{chrony: &Chrony{Chronyc: chronyc}, dir: dir}
	s := &Status{Sources: []Source{
		{Name: "stuck.example", Address: "192.0.2.1", NTS: true},
		{Name: "failing.example", Address: "192.0.2.6", NTS: true},
	}}
	if err := r.retry(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(record)
	want := "-c reload sources\nserver keyed.example iburst nts\n-c reload sources\n" + full
	if string(got) != want {
		t.Errorf("chronyc saw:\n%s\nwant:\n%s", got, want)
	}
	if b, _ := os.ReadFile(sources); string(b) != full {
		t.Errorf("sources left as %q", b)
	}
	// One not in the sourcedir can't be made again.
	if err := r.readd(context.Background(), []string{"elsewhere.example"}); err == nil || !strings.Contains(err.Error(), "elsewhere.example") {
		t.Errorf("%v", err)
	}
}
