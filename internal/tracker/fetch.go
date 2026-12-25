package tracker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/antchfx/xmlquery"
	"github.com/tidwall/gjson"
)

const (
	httpTimeout       = 10 * time.Second
	maxBodyBytes      = 10 << 20
	maxErrorBodyRunes = 200

	// chromeVersion must be refreshed from time to time: a long outdated
	// browser version is itself a bot signal for WAFs.
	chromeVersion   = "145"
	chromeUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" + chromeVersion + ".0.0.0 Safari/537.36"
)

// errCloudflareChallenge marks a Cloudflare JS/managed challenge: it checks
// TLS fingerprint and runs JavaScript, so header spoofing cannot pass it.
var errCloudflareChallenge = errors.New("cloudflare challenge, header spoofing cannot pass it")

// browserHeaders make requests look like a Chrome page load, which passes
// basic WAF rules that block Go's default "Go-http-client" requests.
// Accept-Encoding is left unset on purpose: Go then requests gzip and
// decompresses transparently, while setting it would disable that.
var browserHeaders = map[string]string{
	"User-Agent":                chromeUserAgent,
	"Accept":                    "text/html,application/xhtml+xml,application/xml;q=0.9,application/json;q=0.8,*/*;q=0.7",
	"Accept-Language":           "uk-UA,uk;q=0.9,en-US;q=0.8,en;q=0.7",
	"Sec-Ch-Ua":                 `"Chromium";v="` + chromeVersion + `", "Google Chrome";v="` + chromeVersion + `", "Not_A Brand";v="99"`,
	"Sec-Ch-Ua-Mobile":          "?0",
	"Sec-Ch-Ua-Platform":        `"macOS"`,
	"Sec-Fetch-Dest":            "document",
	"Sec-Fetch-Mode":            "navigate",
	"Sec-Fetch-Site":            "none",
	"Sec-Fetch-User":            "?1",
	"Upgrade-Insecure-Requests": "1",
}

// httpClient is shared so paginated requests reuse keep-alive connections
// and cookies set by the first page are sent with the following ones.
var httpClient = newHTTPClient()

func newHTTPClient() *http.Client {
	jar, err := cookiejar.New(nil)
	if err != nil {
		panic(fmt.Sprintf("cookie jar: %v", err)) // never fails without options
	}
	return &http.Client{Timeout: httpTimeout, Jar: jar}
}

// document is a fetched response parsed once, so several paths can be
// extracted from it without re-parsing. Exactly one of html, xml and json is set.
type document struct {
	html *goquery.Document
	xml  *xmlquery.Node
	base *url.URL // page URL that relative links are resolved against
	json []byte
}

func fetchDocument(ctx context.Context, endpoint string, t *Target) (*document, error) {
	body, contentType, err := executeFetch(ctx, endpoint, t.Headers)
	if err != nil {
		return nil, err
	}
	format := t.Format
	if format == FormatAuto {
		if format, err = detectFormat(contentType); err != nil {
			return nil, err
		}
	}
	doc, err := parseDocument(body, format)
	if err != nil {
		return nil, err
	}
	if doc.base, err = url.Parse(endpoint); err != nil {
		return nil, fmt.Errorf("parse page URL: %w", err)
	}
	return doc, nil
}

func parseDocument(body []byte, format Format) (*document, error) {
	switch format {
	case FormatHTML:
		html, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("parse HTML: %w", err)
		}
		return &document{html: html}, nil
	case FormatXML:
		xml, err := xmlquery.Parse(bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("parse XML: %w", err)
		}
		return &document{xml: xml}, nil
	case FormatJSON:
		// gjson returns nothing for invalid input, which would look like an empty set.
		if !gjson.ValidBytes(body) {
			return nil, fmt.Errorf("invalid JSON body: %s", truncateRunes(string(body), maxErrorBodyRunes))
		}
		return &document{json: body}, nil
	default:
		return nil, fmt.Errorf("unsupported format %q", format)
	}
}

// detectFormat maps the Content-Type header to a parser. Unknown types fail
// instead of guessing, because a wrong parser silently extracts nothing.
func detectFormat(contentType string) (Format, error) {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err == nil {
		switch {
		case mediaType == "text/html", mediaType == "application/xhtml+xml":
			return FormatHTML, nil
		case mediaType == "application/json", mediaType == "text/json", strings.HasSuffix(mediaType, "+json"):
			return FormatJSON, nil
		case mediaType == "application/xml", mediaType == "text/xml", strings.HasSuffix(mediaType, "+xml"):
			return FormatXML, nil
		}
	}
	return FormatAuto, fmt.Errorf(`unsupported content type %q, set "format" explicitly`, contentType)
}

func executeFetch(ctx context.Context, endpoint string, headers map[string]string) (body []byte, contentType string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return nil, "", fmt.Errorf("build request: %w", err)
	}
	for key, val := range browserHeaders {
		req.Header.Set(key, val)
	}
	for key, val := range headers {
		req.Header.Set(key, val)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err = io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("read body: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.Header.Get("Cf-Mitigated") == "challenge" {
			return nil, "", fmt.Errorf("HTTP %d: %w", resp.StatusCode, errCloudflareChallenge)
		}
		return nil, "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncateRunes(strings.TrimSpace(string(body)), maxErrorBodyRunes))
	}
	// Fail instead of truncating: a cut document yields a partial set, which
	// would be reported as removals.
	if len(body) > maxBodyBytes {
		return nil, "", fmt.Errorf("response body exceeds %d bytes", maxBodyBytes)
	}
	return body, resp.Header.Get("Content-Type"), nil
}
