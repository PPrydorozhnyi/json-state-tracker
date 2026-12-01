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
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	body, contentType, err := executeFetch(t.Context(), srv.URL, map[string]string{"User-Agent": "test-agent"})
	if err != nil {
		t.Fatalf("unexpected error %v", err)
	}
	if string(body) != "{}" || contentType != "application/json" {
		t.Errorf("got body %q, content type %q", body, contentType)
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

	_, _, err := executeFetch(t.Context(), srv.URL, nil)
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

	_, _, err := executeFetch(t.Context(), srv.URL, nil)
	if !errors.Is(err, errCloudflareChallenge) {
		t.Errorf("err = %v, want errCloudflareChallenge", err)
	}
}

func TestExecuteFetchRejectsOversizedBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(strings.Repeat("x", maxBodyBytes+1)))
	}))
	t.Cleanup(srv.Close)

	if _, _, err := executeFetch(t.Context(), srv.URL, nil); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("err = %v, want body size error", err)
	}
}

func TestDetectFormat(t *testing.T) {
	tests := map[string]Format{
		"text/html; charset=utf-8":        FormatHTML,
		"application/xhtml+xml":           FormatHTML,
		"application/json":                FormatJSON,
		"application/ld+json":             FormatJSON,
		"text/json":                       FormatJSON,
		"application/xml":                 FormatXML,
		"text/xml; charset=windows-1251":  FormatXML,
		"application/rss+xml":             FormatXML,
		"application/atom+xml; charset=x": FormatXML,
	}
	for contentType, want := range tests {
		if got, err := detectFormat(contentType); err != nil || got != want {
			t.Errorf("detectFormat(%q) = (%q, %v), want %q", contentType, got, err, want)
		}
	}
	for _, contentType := range []string{"", "text/plain", "application/octet-stream", "not a type"} {
		if _, err := detectFormat(contentType); err == nil {
			t.Errorf("detectFormat(%q): expected error", contentType)
		}
	}
}

func TestFetchDocumentFormats(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<a class="t">Кармен</a>`))
		case "/xml":
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = w.Write([]byte(rssFeed))
		case "/plain-json":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(`{"items":["Кармен"]}`))
		case "/broken-json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`<html>maintenance</html>`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":["Кармен"]}`))
		}
	}))
	t.Cleanup(srv.Close)

	tests := []struct {
		name    string
		path    string
		format  Format
		track   string
		want    []string
		wantErr bool
	}{
		{name: "html detected", path: "/html", track: "a.t", want: []string{"Кармен"}},
		{name: "json detected", path: "/json", track: "items", want: []string{"Кармен"}},
		{name: "xml detected", path: "/xml", track: "//item/title", want: []string{"Кармен", "Новорічно-Різдвяний концерт"}},
		{name: "unknown type fails", path: "/plain-json", track: "items", wantErr: true},
		{name: "explicit format skips detection", path: "/plain-json", format: FormatJSON, track: "items", want: []string{"Кармен"}},
		{name: "invalid json fails", path: "/broken-json", track: "items", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := newTestTarget(t, srv.URL+tt.path, tt.track)
			target.Format = tt.format
			doc, err := fetchDocument(t.Context(), target.Endpoint, target)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			got, err := doc.extract(tt.track, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
