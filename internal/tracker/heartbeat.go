package tracker

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

func heartbeat(ctx context.Context, endpoint string) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" || ctx.Err() != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody) //nolint:gosec // G704: operator-only setting, never derived from tracked content
	if err != nil || req.URL.Scheme != "https" || req.URL.Hostname() == "" || req.URL.User != nil {
		log.Print("heartbeat: invalid HTTPS endpoint")
		return
	}
	client := http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req) //nolint:gosec // G704: operator-configured HTTPS endpoint, redirects disabled
	if err != nil {
		// The URL in a transport error contains the private ping token.
		log.Print("heartbeat: delivery failed")
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("heartbeat: HTTP %d", resp.StatusCode)
		return
	}
	// Stable marker for the Termux supervisor, independent of logger prefixes.
	fmt.Println("tracker: heartbeat delivered")
}
