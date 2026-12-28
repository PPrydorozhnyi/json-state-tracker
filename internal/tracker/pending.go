package tracker

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

type pendingScan struct {
	Keys  []string   `json:"keys"`
	Issue guardIssue `json:"issue"`
	Runs  int        `json:"runs"`
}

func (s fileStore) loadPending() (pendingScan, error) {
	data, err := os.ReadFile(filepath.Clean(s.pendingPath))
	if errors.Is(err, fs.ErrNotExist) {
		return pendingScan{}, nil
	}
	if err != nil {
		return pendingScan{}, err
	}
	// Old warning text cannot reliably identify a structured issue. Start
	// confirmation over instead of counting a legacy run as evidence.
	var saved struct {
		Values []string `json:"values"`
		Reason string   `json:"reason"`
		pendingScan
	}
	if err := json.Unmarshal(data, &saved, json.RejectUnknownMembers(true)); err != nil {
		return pendingScan{}, fmt.Errorf("parse pending file: %w", err)
	}
	if saved.Values != nil && saved.Keys == nil && saved.Runs > 0 {
		return pendingScan{}, nil
	}
	if saved.Runs < 1 || saved.Keys == nil || !slices.IsSorted(saved.Keys) || !saved.Issue.isSuspicious() {
		return pendingScan{}, errors.New("invalid pending scan: expected sorted keys, issue and positive runs")
	}
	return saved.pendingScan, nil
}

func (s fileStore) savePending(pending pendingScan) error {
	data, err := json.Marshal(pending, jsontext.WithIndent("  "), jsontext.AllowInvalidUTF8(true))
	if err != nil {
		return err
	}
	return writeFileAtomic(s.pendingPath, data)
}

func (s fileStore) clearPending() error {
	return removeFile(s.pendingPath)
}
