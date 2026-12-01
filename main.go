// Command state-tracker polls JSON APIs, HTML pages or XML feeds, extracts
// tracked values and sends a Telegram notification when a set of values
// changes. Targets come from targets.json (see README).
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"state-tracker/internal/tracker"
	"syscall"
)

func main() {
	// Cancelled on Ctrl+C / SIGTERM so in-flight requests abort promptly.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := tracker.Run(ctx)
	stop()
	if err != nil {
		log.Fatal(err)
	}
}
