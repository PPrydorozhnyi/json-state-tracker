package tracker

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// jsonTarget serves {"items": [...]} from a swappable body.
func jsonTarget(t *testing.T) (target *Target, setItems func(items string)) {
	t.Helper()
	body := &atomic.Pointer[string]{}
	setItems = func(items string) {
		payload := `{"items":[` + items + `]}`
		body.Store(&payload)
	}
	setItems("")
	srv := staticServer(t, "application/json", body)
	return newTestTarget(t, srv.URL, "items"), setItems
}

func savedValues(t *testing.T, target *Target) []string {
	t.Helper()
	set, err := loadSet(target.statePath)
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	return slices.Sorted(maps.Keys(set))
}

func TestTrackTargetBaselineThenChanges(t *testing.T) {
	target, setItems := jsonTarget(t)
	notifier := &recordingNotifier{}

	setItems(`"a","b"`)
	if err := trackTarget(t.Context(), target, notifier.notify); err != nil {
		t.Fatal(err)
	}
	if len(notifier.messages) != 1 || !strings.Contains(notifier.messages[0], "First run") {
		t.Errorf("baseline messages = %q", notifier.messages)
	}

	setItems(`"b","c"`)
	if err := trackTarget(t.Context(), target, notifier.notify); err != nil {
		t.Fatal(err)
	}
	last := notifier.messages[len(notifier.messages)-1]
	if !strings.Contains(last, "Added (1):\n  c") || !strings.Contains(last, "Removed (1):\n  a") {
		t.Errorf("change message = %q", last)
	}
	if got := savedValues(t, target); !slices.Equal(got, []string{"b", "c"}) {
		t.Errorf("state = %q", got)
	}

	before := len(notifier.messages)
	if err := trackTarget(t.Context(), target, notifier.notify); err != nil {
		t.Fatal(err)
	}
	if len(notifier.messages) != before {
		t.Errorf("no change sent a message: %q", notifier.messages[before:])
	}
}

func TestTrackTargetTelegramFailureKeepsOldState(t *testing.T) {
	target, setItems := jsonTarget(t)
	notifier := &recordingNotifier{}
	setItems(`"a"`)
	if err := trackTarget(t.Context(), target, notifier.notify); err != nil {
		t.Fatal(err)
	}

	setItems(`"a","b"`)
	notifier.isFailing = true
	if err := trackTarget(t.Context(), target, notifier.notify); err == nil {
		t.Fatal("expected error when notification fails")
	}
	if got := savedValues(t, target); !slices.Equal(got, []string{"a"}) {
		t.Errorf("state after failed send = %q, want old state", got)
	}

	notifier.isFailing = false
	if err := trackTarget(t.Context(), target, notifier.notify); err != nil {
		t.Fatal(err)
	}
	if last := notifier.messages[len(notifier.messages)-1]; !strings.Contains(last, "Added (1):\n  b") {
		t.Errorf("retry did not resend the change: %q", last)
	}
}

func TestTrackTargetEmptyResultNeedsConfirmation(t *testing.T) {
	target, setItems := jsonTarget(t)
	target.Guard.ConfirmRuns = 3
	notifier := &recordingNotifier{}
	setItems(`"a","b"`)
	if err := trackTarget(t.Context(), target, notifier.notify); err != nil {
		t.Fatal(err)
	}

	setItems("")
	for run := 1; run <= 2; run++ {
		if err := trackTarget(t.Context(), target, notifier.notify); err != nil {
			t.Fatal(err)
		}
		if got := savedValues(t, target); !slices.Equal(got, []string{"a", "b"}) {
			t.Fatalf("run %d: state = %q, want kept", run, got)
		}
	}
	warnings := 0
	for _, msg := range notifier.messages {
		if strings.Contains(msg, "Suspicious scan") {
			warnings++
		}
	}
	if warnings != 1 {
		t.Errorf("suspicious warnings = %d, want 1 (only first run)", warnings)
	}

	if err := trackTarget(t.Context(), target, notifier.notify); err != nil {
		t.Fatal(err)
	}
	if got := savedValues(t, target); len(got) != 0 {
		t.Errorf("state after %d confirming runs = %q, want empty", target.Guard.ConfirmRuns, got)
	}
	if last := notifier.messages[len(notifier.messages)-1]; !strings.Contains(last, "Removed (2):") {
		t.Errorf("confirmed removal message = %q", last)
	}
	if _, err := os.Stat(pendingPath(target.statePath)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("pending file not removed: %v", err)
	}
}

func TestTrackTargetRecoveryResetsPending(t *testing.T) {
	target, setItems := jsonTarget(t)
	notifier := &recordingNotifier{}
	setItems(`"a"`)
	if err := trackTarget(t.Context(), target, notifier.notify); err != nil {
		t.Fatal(err)
	}

	setItems("")
	if err := trackTarget(t.Context(), target, notifier.notify); err != nil {
		t.Fatal(err)
	}
	setItems(`"a"`) // page recovered
	if err := trackTarget(t.Context(), target, notifier.notify); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pendingPath(target.statePath)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("pending file kept after recovery: %v", err)
	}
	setItems("") // a new outage starts counting from 1 again
	if err := trackTarget(t.Context(), target, notifier.notify); err != nil {
		t.Fatal(err)
	}
	if got := savedValues(t, target); !slices.Equal(got, []string{"a"}) {
		t.Errorf("state = %q, want kept", got)
	}
}

func TestGuardIsSuspicious(t *testing.T) {
	old := toSet([]string{"a", "b", "c", "d"})
	tests := []struct {
		newSet map[string]bool
		name   string
		guard  Guard
		want   bool
	}{
		{name: "everything gone", newSet: map[string]bool{}, want: true},
		{name: "ratio disabled", newSet: toSet([]string{"x"}), want: false},
		{name: "ratio exceeded", guard: Guard{MaxRemovedRatio: 0.5}, newSet: toSet([]string{"a"}), want: true},
		{name: "ratio not exceeded", guard: Guard{MaxRemovedRatio: 0.5}, newSet: toSet([]string{"a", "b"}), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.guard.isSuspicious(old, tt.newSet); got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
	if (Guard{}).isSuspicious(map[string]bool{}, map[string]bool{}) {
		t.Error("empty old state is never suspicious")
	}
}

func TestTrackTargetPartialScanReportsAdditionsAndSavesUnion(t *testing.T) {
	disablePageDelay(t)
	opera := func(title string) eventCard { return eventCard{title: title} }
	var isPage1Failing atomic.Bool
	srv, _ := pagedServer(t, func(page int) (string, bool) {
		switch page {
		case 0:
			return operaPage(opera("A"), opera("New")), true
		case 1:
			return operaPage(opera("B")), !isPage1Failing.Load()
		default:
			return operaPage(), true
		}
	})
	target := paginatedTarget(t, srv.URL, titlePath, 5)
	if err := saveSet(target.statePath, toSet([]string{"A", "B"})); err != nil {
		t.Fatal(err)
	}
	notifier := &recordingNotifier{}

	isPage1Failing.Store(true)
	if err := trackTarget(t.Context(), target, notifier.notify); err != nil {
		t.Fatal(err)
	}
	msg := notifier.messages[len(notifier.messages)-1]
	if !strings.Contains(msg, "Partial scan") || !strings.Contains(msg, "Added (1):\n  New") || strings.Contains(msg, "Removed") {
		t.Errorf("partial message = %q", msg)
	}
	if got := savedValues(t, target); !slices.Equal(got, []string{"A", "B", "New"}) {
		t.Errorf("state = %q, want union", got)
	}
}

func TestTrackTargetPartialFirstRunSavesNothing(t *testing.T) {
	disablePageDelay(t)
	srv, _ := pagedServer(t, func(page int) (string, bool) {
		return operaPage(eventCard{title: "A"}), page == 0
	})
	target := paginatedTarget(t, srv.URL, titlePath, 5)
	notifier := &recordingNotifier{}

	if err := trackTarget(t.Context(), target, notifier.notify); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target.statePath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("baseline saved from partial scan: %v", err)
	}
}

func TestTrackTargetFetchErrorKeepsState(t *testing.T) {
	target, setItems := jsonTarget(t)
	notifier := &recordingNotifier{}
	setItems(`"a"`)
	if err := trackTarget(t.Context(), target, notifier.notify); err != nil {
		t.Fatal(err)
	}
	target.Endpoint += "/unreachable\x7f"
	if err := trackTarget(t.Context(), target, notifier.notify); err == nil {
		t.Fatal("expected fetch error")
	}
	if got := savedValues(t, target); !slices.Equal(got, []string{"a"}) {
		t.Errorf("state = %q", got)
	}
}

func TestRunTargetsContinuesAfterFailure(t *testing.T) {
	good, setItems := jsonTarget(t)
	setItems(`"a"`)
	bad := newTestTarget(t, "http://127.0.0.1:0/", "items")
	bad.Name = "bad"
	notifier := &recordingNotifier{}
	var reports []string
	report := func(_ context.Context, msg string) { reports = append(reports, msg) }

	err := runTargets(t.Context(), []Target{*bad, *good}, notifier.notify, report)
	if err == nil || !strings.Contains(err.Error(), "bad:") {
		t.Errorf("err = %v, want bad target error", err)
	}
	if len(reports) != 1 || !strings.HasPrefix(reports[0], "[bad] fetch failed") {
		t.Errorf("reports = %q", reports)
	}
	if got := savedValues(t, good); !slices.Equal(got, []string{"a"}) {
		t.Errorf("good target state = %q, want saved", got)
	}
}
