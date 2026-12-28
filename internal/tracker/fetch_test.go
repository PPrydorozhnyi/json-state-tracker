package tracker

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestExecuteFetchSendsBrowserHeadersWithOverrides(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	body, err := executeFetch(t.Context(), srv.URL, map[string]string{"User-Agent": "test-agent"})
	if err != nil {
		t.Fatalf("unexpected error %v", err)
	}
	if string(body) != "{}" {
		t.Errorf("got body %q", body)
	}
	if ua := got.Get("User-Agent"); ua != "test-agent" {
		t.Errorf("User-Agent = %q, want target override", ua)
	}
	if lang := got.Get("Accept-Language"); lang != browserHeaders["Accept-Language"] {
		t.Errorf("Accept-Language = %q, want browser default", lang)
	}
	if got.Get("Sec-Fetch-Mode") != "navigate" {
		t.Error("missing Sec-Fetch-Mode browser header")
	}
}

func TestExecuteFetchTruncatesErrorBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(strings.Repeat("x", 5000)))
	}))
	t.Cleanup(srv.Close)

	_, err := executeFetch(t.Context(), srv.URL, nil)
	if err == nil {
		t.Fatal("expected error for HTTP 500")
	}
	if !strings.HasPrefix(err.Error(), "HTTP 500: ") {
		t.Errorf("error = %q, want HTTP 500 prefix", err)
	}
	if got, limit := len(err.Error()), len("HTTP 500: ")+maxErrorBodyRunes; got > limit {
		t.Errorf("error length %d, want <= %d", got, limit)
	}
}

func TestExecuteFetchDetectsCloudflareChallenge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cf-Mitigated", "challenge")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<html>Just a moment...</html>"))
	}))
	t.Cleanup(srv.Close)

	_, err := executeFetch(t.Context(), srv.URL, nil)
	if !errors.Is(err, errCloudflareChallenge) {
		t.Errorf("err = %v, want errCloudflareChallenge", err)
	}
}

func TestExecuteFetchRejectsOversizedBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", maxBodyBytes+1)))
	}))
	t.Cleanup(srv.Close)

	if _, err := executeFetch(t.Context(), srv.URL, nil); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("err = %v, want body size error", err)
	}
}

func TestFetchDocumentUsesExplicitFormatRegardlessOfHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/html-as-plain":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(`<a class="t">Кармен</a>`))
		case "/xml-no-header":
			w.Header()["Content-Type"] = nil
			_, _ = w.Write([]byte(rssFeed))
		case "/json-misleading":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`{"items":["Кармен"]}`))
		case "/broken-json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`<html>maintenance</html>`))
		}
	}))
	t.Cleanup(srv.Close)

	tests := []struct {
		name    string
		path    string
		format  Format
		item    string
		want    []string
		wantErr bool
	}{
		{name: "html with text/plain header", path: "/html-as-plain", format: FormatHTML, item: "a.t", want: []string{"Кармен"}},
		{name: "xml without content-type", path: "/xml-no-header", format: FormatXML, item: "//item/title", want: []string{"Кармен", "Новорічно-Різдвяний концерт"}},
		{name: "json with text/html header", path: "/json-misleading", format: FormatJSON, item: "items", want: []string{"Кармен"}},
		{name: "invalid json still fails", path: "/broken-json", format: FormatJSON, item: "items", wantErr: true},
		{name: "unsupported format fails", path: "/html-as-plain", format: Format("yaml"), item: "a.t", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := newTestTarget(t, tt.format, srv.URL+tt.path, tt.item)
			doc, err := fetchDocument(t.Context(), target.Endpoint, target)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			items, err := doc.extractItems(target)
			if err != nil {
				t.Fatal(err)
			}
			if got := valuesOf(items); !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
