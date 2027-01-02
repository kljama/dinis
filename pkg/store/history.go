package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// FleetSample is the number of hosts for each status at one time.
type FleetSample struct {
	Time    time.Time `json:"time"`
	Up      int       `json:"up"`
	Down    int       `json:"down"`
	Pending int       `json:"pending"`
}

// fleetHistory is the content of the history file.
type fleetHistory struct {
	Samples []FleetSample `json:"samples"`
}

// maxFleetHistoryBytes is the largest history file that DINIS reads. DINIS writes at most
// 2016 samples, and a file with them has less than 200,000 bytes.
const maxFleetHistoryBytes = 1 << 20

// FleetHistoryPath returns the file that holds the fleet history, next to the data file
// (data/dinis.json -> data/dinis.history.json).
func (s *Store) FleetHistoryPath() string {
	return strings.TrimSuffix(s.filePath, filepath.Ext(s.filePath)) + ".history.json"
}

// ErrFleetHistoryContent marks an error of LoadFleetHistory about the content: DINIS read
// the file, but it cannot use it. Each other error says that DINIS did not read the file.
var ErrFleetHistoryContent = errors.New("content that DINIS cannot use")

// LoadFleetHistory returns the samples of the history file, as they are in the file. It
// returns nothing if there is no file. The text of an error can have a part of the content
// of the file: quote it before you write it to the log.
func (s *Store) LoadFleetHistory() ([]FleetSample, error) {
	path := s.FleetHistoryPath()
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Not a directory and not a pipe, which would block the start
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("the file is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// One byte more than the maximum shows that the file is too large
	raw, err := io.ReadAll(io.LimitReader(f, maxFleetHistoryBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxFleetHistoryBytes {
		return nil, fmt.Errorf("%w: the file is larger than %d bytes", ErrFleetHistoryContent, maxFleetHistoryBytes)
	}
	var history fleetHistory
	if err := json.Unmarshal(raw, &history); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrFleetHistoryContent, err)
	}
	// Without this check, the next sample replaces such a file with no warning
	if history.Samples == nil {
		return nil, fmt.Errorf("%w: the file has no list of samples", ErrFleetHistoryContent)
	}
	return history.Samples, nil
}

// SaveFleetHistory writes the history file. Only the owner can read it. It does not touch
// the main data file. Only one goroutine at a time calls this function.
func (s *Store) SaveFleetHistory(samples []FleetSample) error {
	raw, err := json.Marshal(fleetHistory{Samples: samples})
	if err != nil {
		return fmt.Errorf("failed to encode the fleet history: %w", err)
	}
	return writeFileAtomicMode(s.FleetHistoryPath(), raw, 0600)
}
