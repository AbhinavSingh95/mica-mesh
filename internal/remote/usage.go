package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Usage persists aggregate reservation counts for the owner’s Controller.
type Usage struct {
	mu     sync.Mutex
	lease  *os.File
	path   string
	totals usageTotals
	dirty  bool
}

type usageTotals struct {
	Since    time.Time         `json:"since"`
	Requests map[string]uint64 `json:"requests_by_model"`
	Peak     uint64            `json:"peak_concurrent"`
}

// OpenUsage grants one Controller ownership of its state directory until Close.
// Separate processes using the same directory would otherwise lose updates.
func OpenUsage(dir string) (_ *Usage, err error) {
	lease, err := os.OpenFile(filepath.Join(dir, "controller.lock"), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, lease.Close())
		}
	}()
	if err := unix.Flock(int(lease.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, fmt.Errorf("lock Controller state. Stop the other Controller using this directory: %w", err)
	}
	u := &Usage{lease: lease, path: filepath.Join(dir, "usage.json")}
	data, err := readRecord(u.path)
	if errors.Is(err, os.ErrNotExist) {
		u.totals.Since = time.Now().UTC()
		u.totals.Requests = make(map[string]uint64)
		if err := u.save(false); err != nil {
			return nil, err
		}
		return u, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &u.totals); err != nil || u.totals.Requests == nil || u.totals.Since.IsZero() {
		return nil, errors.New("invalid usage.json. Restore the owner's saved aggregate file")
	}
	return u, nil
}

// Record counts one reservation. The scheduler captures concurrency at admission.
func (u *Usage) Record(model string, concurrent int) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	// Admission has already happened. A failed write must keep its count
	// and peak in the next snapshot, even if the rename already succeeded.
	u.totals.Peak = max(u.totals.Peak, uint64(concurrent))
	u.totals.Requests[model]++
	err := u.save(true)
	u.dirty = err != nil
	return err
}

func (u *Usage) save(replace bool) error {
	data, err := json.MarshalIndent(u.totals, "", "  ")
	if err != nil {
		return err
	}
	return publish(u.path, append(data, '\n'), replace)
}

// UsageReport reads an atomic snapshot for local inspection or export.
func UsageReport(dir string) ([]byte, error) {
	return readRecord(filepath.Join(dir, "usage.json"))
}

// Close retries a failed snapshot before releasing the state directory.
// The Controller calls it after all admitted requests end.
func (u *Usage) Close() error {
	var err error
	if u.dirty {
		err = u.save(true)
	}
	return errors.Join(err, u.lease.Close())
}
