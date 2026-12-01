package tracker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// maxMessageRunes stays below Telegram's 4096 limit to leave room for the
	// "(i/n)" chunk marker.
	maxMessageRunes = 4000
	notifyTimeout   = 10 * time.Second
	telegramAPIBase = "https://api.telegram.org"
)

// notifyFunc delivers a message; trackTarget takes it so tests can fake Telegram.
type notifyFunc func(ctx context.Context, msg string) error

type telegram struct {
	token   string
	chatID  string
	apiBase string
}

func newTelegram(token, chatID string) telegram {
	return telegram{token: token, chatID: chatID, apiBase: telegramAPIBase}
}

// send delivers msg, split into several messages when it exceeds the
// Telegram length limit.
func (tg telegram) send(ctx context.Context, msg string) error {
	chunks := splitMessage(msg, maxMessageRunes)
	for i, chunk := range chunks {
		if len(chunks) > 1 {
			chunk = fmt.Sprintf("(%d/%d)\n%s", i+1, len(chunks), chunk)
		}
		if err := tg.sendMessage(ctx, chunk); err != nil {
			return fmt.Errorf("message %d/%d: %w", i+1, len(chunks), err)
		}
	}
	return nil
}

// sendDetached reports msg on a context detached from ctx's cancellation, so
// an error report still goes out after SIGTERM cancelled ctx. Failures are
// only logged, since there is no other channel left to report them.
func (tg telegram) sendDetached(ctx context.Context, msg string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), notifyTimeout)
	defer cancel()
	if err := tg.send(ctx, msg); err != nil {
		log.Printf("telegram notify failed: %v", err)
	}
}

func (tg telegram) sendMessage(ctx context.Context, text string) error {
	apiURL := fmt.Sprintf("%s/bot%s/sendMessage", tg.apiBase, tg.token)
	form := url.Values{
		"chat_id":              {tg.chatID},
		"text":                 {text},
		"link_preview_options": {`{"is_disabled":true}`},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("build telegram request failed") // err would include the token-bearing URL
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := httpClient.Do(req)
	if err != nil {
		// *url.Error prints the request URL, which embeds the bot token.
		if urlErr, ok := errors.AsType[*url.Error](err); ok {
			err = urlErr.Err
		}
		return fmt.Errorf("telegram request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyRunes))
		return fmt.Errorf("telegram HTTP %d: %s", resp.StatusCode, body)
	}
	return nil
}

func diffSets(oldSet, newSet map[string]bool) (added, removed []string) {
	for v := range newSet {
		if !oldSet[v] {
			added = append(added, v)
		}
	}
	for v := range oldSet {
		if !newSet[v] {
			removed = append(removed, v)
		}
	}
	slices.Sort(added)
	slices.Sort(removed)
	return added, removed
}

func formatChanges(t *Target, added, removed []string) string {
	var buf strings.Builder
	fmt.Fprintf(&buf, "[%s] State changed: %s\n", t.Name, t.Endpoint)

	if len(added) > 0 {
		fmt.Fprintf(&buf, "\nAdded (%d):\n", len(added))
		for _, v := range added {
			fmt.Fprintf(&buf, "  %s\n", v)
		}
	}
	if len(removed) > 0 {
		fmt.Fprintf(&buf, "\nRemoved (%d):\n", len(removed))
		for _, v := range removed {
			fmt.Fprintf(&buf, "  %s\n", v)
		}
	}
	return buf.String()
}

// splitMessage cuts msg on line boundaries into chunks of at most limit runes.
// A single line longer than limit is cut on rune boundaries, never inside a
// multi-byte character, because Telegram rejects invalid UTF-8.
func splitMessage(msg string, limit int) []string {
	var chunks []string
	var current strings.Builder
	currentRunes := 0
	flush := func() {
		if chunk := strings.TrimRight(current.String(), "\n"); chunk != "" {
			chunks = append(chunks, chunk)
		}
		current.Reset()
		currentRunes = 0
	}
	for line := range strings.Lines(msg) {
		for _, part := range splitRunes(line, limit) {
			n := utf8.RuneCountInString(part)
			if currentRunes+n > limit {
				flush()
			}
			current.WriteString(part)
			currentRunes += n
		}
	}
	flush()
	return chunks
}

// splitRunes cuts s into pieces of at most n runes.
func splitRunes(s string, n int) []string {
	if utf8.RuneCountInString(s) <= n {
		return []string{s}
	}
	var parts []string
	for chunk := range slices.Chunk([]rune(s), n) {
		parts = append(parts, string(chunk))
	}
	return parts
}

// truncateRunes cuts s to at most n runes, never splitting a multi-byte
// character.
func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
