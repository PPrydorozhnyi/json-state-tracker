// Package tracker polls JSON APIs, HTML pages and XML feeds, extracts tracked
// values and sends a Telegram notification when the set of values changes.
package tracker

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
)

// Run tracks every configured target. One failing target doesn't stop the
// others; their errors are reported to Telegram and returned joined.
func Run(ctx context.Context) error {
	token, chatID := os.Getenv("TELEGRAM_BOT_TOKEN"), os.Getenv("TELEGRAM_CHAT_ID")
	if token == "" || chatID == "" {
		return errors.New("TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID must be set")
	}
	tg := newTelegram(token, chatID)

	targets, err := loadTargets()
	if err != nil {
		tg.sendDetached(ctx, fmt.Sprintf("Bad config: %v", err))
		return fmt.Errorf("bad config: %w", err)
	}
	err = runTargets(ctx, targets, stateDir, tg.send, tg.sendDetached)
	// Liveness measures a completed scan, not the health of individual targets.
	heartbeat(ctx, os.Getenv("HEALTHCHECKS_URL"))
	return err
}

func runTargets(ctx context.Context, targets []Target, dir string, notify notifyFunc, report func(context.Context, string)) error {
	var errs []error
	for i := range targets {
		t := &targets[i]
		if !t.Enabled {
			t.logf("disabled, skipping")
			continue
		}
		if ctx.Err() != nil {
			errs = append(errs, fmt.Errorf("%s: skipped: %w", t.Name, ctx.Err()))
			continue
		}
		if err := trackTarget(ctx, t, newFileStore(dir, t.Name), notify); err != nil {
			t.logf("%v", err)
			report(ctx, fmt.Sprintf("[%s] %v", t.Name, err))
			errs = append(errs, fmt.Errorf("%s: %w", t.Name, err))
		}
	}
	if len(errs) > 0 {
		log.Printf("%d of %d targets failed", len(errs), len(targets))
	}
	return errors.Join(errs...)
}
