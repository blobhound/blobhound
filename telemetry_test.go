package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"blobhound/internal/testapi"
	"github.com/google/go-cmp/cmp"
	"github.com/zalando/go-keyring"
)

type captureTransport struct {
	t      *testing.T
	events []map[string]any
}

func (c *captureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.t.Helper()
	if r.Method != "POST" || r.URL.String() != "https://us.i.posthog.com/i/v0/e/" {
		c.t.Fatalf("unexpected destination %s", r.URL)
	}
	if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) > time.Second {
		c.t.Error("unbounded telemetry")
	}
	if r.Header.Get("Content-Type") != "application/json" || r.Header.Get("User-Agent") != "" || len(r.Header) != 2 {
		c.t.Errorf("unexpected headers %v", r.Header)
	}
	var event map[string]any
	err := json.NewDecoder(r.Body).Decode(&event)
	_ = r.Body.Close()
	if err != nil {
		c.t.Fatal(err)
	}
	c.events = append(c.events, event)
	if len(c.events) == 1 {
		return &http.Response{StatusCode: http.StatusTemporaryRedirect, Header: http.Header{"Location": {"https://example.org/"}}, Body: http.NoBody}, nil
	}
	return nil, errors.New("offline")
}

func isolateTelemetry(t *testing.T) *captureTransport {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("BLOBHOUND_IDENTITY", filepath.Join(dir, "private-identity"))
	t.Setenv("BLOBHOUND_IDENTITY_MODE", "keyring")
	t.Setenv("BLOBHOUND_STORAGE", "hosted")
	t.Setenv("BLOBHOUND_ALLOW_LOOPBACK_HTTP", "1")
	t.Setenv("DO_NOT_TRACK", "")
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	tr := &captureTransport{t: t}
	previous := posthogClient.Transport
	posthogClient.Transport = tr
	t.Cleanup(func() { posthogClient.Transport = previous })
	return tr
}

func TestTelemetryConsent(t *testing.T) {
	tr := isolateTelemetry(t)
	t.Setenv("BLOBHOUND_URL", testapi.New(t))
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	_, _ = io.WriteString(w, "yes\n")
	_ = w.Close()
	in := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = in }()
	if !json.Valid([]byte(cliOutput(t, "init"))) {
		t.Fatal("expected init JSON")
	}
	if b, err := io.ReadAll(r); err != nil || string(b) != "yes\n" {
		t.Fatal("init consumed piped input")
	}
	if cliOutput(t, "telemetry") != "off\n" {
		t.Fatal("telemetry must start off")
	}
	cliOutput(t, "limits")
	if err := run(t.Context(), []string{"telemetry", "maybe"}); err == nil {
		t.Fatal("unexpected preference")
	}
	if cliOutput(t, "telemetry", "on") != "on\n" || cliOutput(t, "telemetry", "status") != "on\n" {
		t.Fatal("opt-in was not saved")
	}
	cliOutput(t, "--help")
	version := strings.TrimSpace(strings.TrimPrefix(cliOutput(t, "--version"), "blobhound version "))
	cliOutput(t, "search", "--help")
	for _, a := range [][]string{{"unknown-private-command"}, {"get"}, {"put", "private-missing-file"}} {
		if err := run(t.Context(), a); err == nil {
			t.Fatal("expected error")
		}
	}
	if len(tr.events) > 0 {
		t.Fatal("reported before consent, settings, help or a failed command")
	}
	for range 2 {
		if !json.Valid([]byte(cliOutput(t, "search", "--project", "private project", "--tag", "private tag", "private query"))) {
			t.Fatal("telemetry changed command output")
		}
	}
	if len(tr.events) != 2 {
		t.Fatalf("got %d events", len(tr.events))
	}
	for _, event := range tr.events {
		id, ok := event["distinct_id"].(string)
		if !ok || id == "" || tr.events[0]["distinct_id"] == tr.events[1]["distinct_id"] {
			t.Fatal("expected one fresh ID per event")
		}
		want := map[string]any{
			"event": "cli_command", "api_key": posthogToken, "distinct_id": id,
			"properties": map[string]any{
				"command": "search", "cli_version": version,
				"$geoip_disable": true, "$process_person_profile": false,
			},
		}
		if diff := cmp.Diff(want, event); diff != "" {
			t.Fatal(diff)
		}
	}
	t.Setenv("DO_NOT_TRACK", "1")
	if cliOutput(t, "telemetry", "status") != "off\n" || run(t.Context(), []string{"telemetry", "on"}) == nil {
		t.Error("ignored DO_NOT_TRACK")
	}
	cliOutput(t, "limits")
	t.Setenv("DO_NOT_TRACK", "")
	if cliOutput(t, "telemetry", "off") != "off\n" || cliOutput(t, "telemetry") != "off\n" {
		t.Fatal("failed to opt out")
	}
	cliOutput(t, "limits")
	if len(tr.events) != 2 {
		t.Fatal("unexpected event after opt-out")
	}
}

func TestTelemetryInvalidConfig(t *testing.T) {
	tr := isolateTelemetry(t)
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "blobhound", "telemetry")
	if err := saveTelemetry(path, "bad setting"); err != nil {
		t.Fatal(err)
	}
	if enabled, missing := readTelemetry(path); enabled || missing {
		t.Fatal("accepted malformed file")
	}
	cliOutput(t, "limits")
	t.Setenv("XDG_CONFIG_HOME", path)
	t.Setenv("HOME", path)
	if err := run(t.Context(), []string{"telemetry", "on"}); err == nil {
		t.Fatal("saved to invalid directory")
	}
	cliOutput(t, "limits")
	if len(tr.events) != 0 {
		t.Error("sent with invalid configuration")
	}
}
