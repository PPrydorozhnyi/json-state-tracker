package tracker

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"testing"
)

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func useTransport(t *testing.T, transport fakeTransport) {
	t.Helper()
	previous := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = previous })
}

func TestHeartbeatPrivacy(t *testing.T) {
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previous) })
	calls := 0
	useTransport(t, func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return nil, errors.New(req.URL.String())
		}
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://other.invalid/"}}}, nil
	})
	const endpoint = "https://example.invalid/private-token"
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	heartbeat(ctx, endpoint)
	heartbeat(t.Context(), "")
	heartbeat(t.Context(), "   ")
	if calls != 0 || logs.Len() != 0 {
		t.Fatal("disabled or cancelled heartbeat was not silent")
	}
	heartbeat(t.Context(), "http://example.invalid/private-token")
	heartbeat(t.Context(), endpoint)
	heartbeat(t.Context(), endpoint)
	if calls != 2 || strings.Contains(logs.String(), "private-token") {
		t.Fatal("unexpected request count or leaked URL")
	}
}

func TestRunHeartbeatAfterTargetFailureOnly(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("TELEGRAM_BOT_TOKEN", "fake")
	t.Setenv("TELEGRAM_CHAT_ID", "123")
	t.Setenv("HEALTHCHECKS_URL", "https://heartbeat.invalid/ping")
	t.Setenv("TARGETS_FILE", "targets.json")
	t.Setenv("TARGET_SECRETS", "")
	t.Setenv("MASK_SECRETS", "false")
	pings := 0
	useTransport(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "heartbeat.invalid":
			pings++
		case "target.invalid":
			return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})
	if Run(t.Context()) == nil || pings != 0 {
		t.Fatal("missing config must not ping")
	}
	config := `[{"name":"sample","endpoint":"https://target.invalid","format":"json",
		"item_path":"items","fields":[{"name":"title","path":"title"}]}]`
	if err := os.WriteFile("targets.json", []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if Run(t.Context()) == nil || pings != 1 {
		t.Fatal("target failure must still ping and return an error")
	}
}
