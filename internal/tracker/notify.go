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

	"github.com/tidwall/gjson"
)

const (
	// maxMessageRunes stays below Telegram's 4096 limit to leave room for the
	// "(i/n)" chunk marker.
	maxMessageRunes = 4000
	// maxCaptionRunes stays below Telegram's 1024 limit, which counts UTF-16
	// units, so an emoji takes two.
	maxCaptionRunes = 1000
	notifyTimeout   = 10 * time.Second
	telegramAPIBase = "https://api.telegram.org"

	maxTelegramErrorBytes = 4 << 10

	maxSendAttempts = 5
	// maxRetryAfter bounds the wait for a rate limit. A longer ban is reported
	// as a failure, and the next run resends.
	maxRetryAfter = 2 * time.Minute
)

// messageDelay is the pause between messages, since Telegram limits bursts to
// one chat. It is a var only so tests can disable it.
var messageDelay = time.Second

// message is one Telegram notification, sent as a captioned photo when
// photoURL is set.
type message struct {
	text     string
	photoURL string
}

// notifyFunc delivers a message; trackTarget takes it so tests can fake Telegram.
type notifyFunc func(ctx context.Context, msg message) error

type telegram struct {
	lastSent time.Time
	token    string
	chatID   string
	apiBase  string
}

func newTelegram(token, chatID string) *telegram {
	return &telegram{token: token, chatID: chatID, apiBase: telegramAPIBase}
}

// telegramError is a non-2xx Bot API response.
type telegramError struct {
	body       string
	status     int
	retryAfter time.Duration // set for HTTP 429
}

func (e *telegramError) Error() string {
	return fmt.Sprintf("telegram HTTP %d: %s", e.status, truncateRunes(e.body, maxErrorBodyRunes))
}

// send delivers msg. A photo Telegram refuses, or whose caption is too long,
// is sent as text with the image URL, so a bad image can't block the change.
func (tg *telegram) send(ctx context.Context, msg message) error {
	if msg.photoURL == "" {
		return tg.sendText(ctx, msg.text)
	}
	if utf8.RuneCountInString(msg.text) <= maxCaptionRunes {
		err := tg.call(ctx, "sendPhoto", url.Values{
			"photo":   {msg.photoURL},
			"caption": {msg.text},
		})
		apiErr, isAPIErr := errors.AsType[*telegramError](err)
		if !isAPIErr || apiErr.status != http.StatusBadRequest {
			return err
		}
		log.Printf("telegram refused photo %s, sending text: %v", msg.photoURL, err)
	}
	return tg.sendText(ctx, msg.text+"\n"+msg.photoURL)
}

// sendText delivers text, split into several messages when it exceeds the
// Telegram length limit.
func (tg *telegram) sendText(ctx context.Context, text string) error {
	chunks := splitMessage(text, maxMessageRunes)
	for i, chunk := range chunks {
		if len(chunks) > 1 {
			chunk = fmt.Sprintf("(%d/%d)\n%s", i+1, len(chunks), chunk)
		}
		err := tg.call(ctx, "sendMessage", url.Values{
			"text":                 {chunk},
			"link_preview_options": {`{"is_disabled":true}`},
		})
		if err != nil {
			return fmt.Errorf("message %d/%d: %w", i+1, len(chunks), err)
		}
	}
	return nil
}

// sendDetached reports msg on a context detached from ctx's cancellation, so
// an error report still goes out after SIGTERM cancelled ctx. Failures are
// only logged, since there is no other channel left to report them.
func (tg *telegram) sendDetached(ctx context.Context, msg string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), notifyTimeout)
	defer cancel()
	if err := tg.sendText(ctx, msg); err != nil {
		log.Printf("telegram notify failed: %v", err)
	}
}

// call invokes a Bot API method, keeping messageDelay between messages and
// waiting out rate limits.
func (tg *telegram) call(ctx context.Context, method string, form url.Values) error {
	form.Set("chat_id", tg.chatID)
	for attempt := 1; ; attempt++ {
		if err := sleepContext(ctx, time.Until(tg.lastSent.Add(messageDelay))); err != nil {
			return err
		}
		err := tg.post(ctx, method, form)
		tg.lastSent = time.Now()

		apiErr, isAPIErr := errors.AsType[*telegramError](err)
		if !isAPIErr || apiErr.status != http.StatusTooManyRequests ||
			attempt == maxSendAttempts || apiErr.retryAfter > maxRetryAfter {
			return err
		}
		log.Printf("telegram rate limit, retrying in %v", apiErr.retryAfter)
		if err := sleepContext(ctx, apiErr.retryAfter); err != nil {
			return err
		}
	}
}

func (tg *telegram) post(ctx context.Context, method string, form url.Values) error {
	apiURL := fmt.Sprintf("%s/bot%s/%s", tg.apiBase, tg.token, method)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, strings.NewReader(form.Encode())) //nolint:gosec // G704: host is the constant Telegram API base
	if err != nil {
		return errors.New("build telegram request failed") // err would include the token-bearing URL
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := httpClient.Do(req) //nolint:gosec // G704: see above
	if err != nil {
		// *url.Error prints the request URL, which embeds the bot token.
		if urlErr, ok := errors.AsType[*url.Error](err); ok {
			err = urlErr.Err
		}
		return fmt.Errorf("telegram request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxTelegramErrorBytes))
		retryAfter := gjson.GetBytes(body, "parameters.retry_after").Int()
		return &telegramError{
			body:       string(body),
			status:     resp.StatusCode,
			retryAfter: time.Duration(retryAfter) * time.Second,
		}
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

// photoMessages builds one photo message per value that has an image, and
// returns the values without one for the caller's text message.
func photoMessages(t *Target, heading string, values []string, images map[string]string) (photos []message, rest []string) {
	for _, v := range values {
		if images[v] == "" {
			rest = append(rest, v)
			continue
		}
		photos = append(photos, message{
			text:     fmt.Sprintf("[%s] %s:\n%s", t.Name, heading, v),
			photoURL: images[v],
		})
	}
	return photos, rest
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
