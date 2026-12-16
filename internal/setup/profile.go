package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"golang.org/x/sys/unix"
)

// HardwareProfileFilename is the saved diagnostic inventory file.
const HardwareProfileFilename = "hardware-profile.json"

// HardwareProfile is a diagnostic snapshot, not a readiness or capacity check.
type HardwareProfile struct {
	Schema           int                  `json:"schema"`
	CapturedAt       time.Time            `json:"captured_at"`
	OS               string               `json:"os"`
	Hardware         *meshv1.HardwareInfo `json:"hardware"`
	MetalBudgetBytes uint64               `json:"metal_budget_bytes,omitempty"`
}

const maxHardwareProfileBytes = 64 * 1024

// LoadHardwareProfile reads saved inventory without creating files.
// Missing data preserves os.ErrNotExist for callers that show an empty state.
func LoadHardwareProfile(ctx context.Context, dataRoot string) (profile HardwareProfile, err error) {
	if err := ctx.Err(); err != nil {
		return HardwareProfile{}, err
	}
	root, err := openDataRoot(dataRoot, false)
	if err != nil {
		return HardwareProfile{}, fmt.Errorf("open hardware profile directory: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	file, err := openRegular(int(root.Fd()), HardwareProfileFilename)
	if err != nil {
		return HardwareProfile{}, fmt.Errorf("open hardware profile: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(file, maxHardwareProfileBytes+1))
	if err := errors.Join(readErr, file.Close()); err != nil {
		return HardwareProfile{}, fmt.Errorf("read hardware profile: %w", err)
	}
	if len(data) > maxHardwareProfileBytes {
		return HardwareProfile{}, errors.New("hardware profile exceeds 64 KiB")
	}
	fields := map[string]bool{"schema": true, "captured_at": true, "os": true, "hardware": true, "metal_budget_bytes": true, "hostname": true, "architecture": true, "cpu": true, "cpu_cores": true, "ram_bytes": true, "gpu": true, "gpu_memory_bytes": true, "unified_memory": true}
	if err := strictJSONFields(data, fields); err != nil {
		return HardwareProfile{}, fmt.Errorf("invalid hardware profile: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&profile); err != nil {
		return HardwareProfile{}, fmt.Errorf("decode hardware profile: %w", err)
	}
	if err := validateHardwareProfile(profile); err != nil {
		return HardwareProfile{}, err
	}
	if err := ctx.Err(); err != nil {
		return HardwareProfile{}, err
	}
	return profile, nil
}

// SaveHardwareProfile atomically replaces saved inventory with a private record.
// It needs no release metadata or prepared model. Failed validation and canceled
// work leave any previous record in place.
func SaveHardwareProfile(ctx context.Context, dataRoot string, profile HardwareProfile) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateHardwareProfile(profile); err != nil {
		return err
	}
	profile.CapturedAt = profile.CapturedAt.UTC()
	data, err := json.Marshal(profile)
	if err != nil {
		return fmt.Errorf("encode hardware profile: %w", err)
	}
	if len(data) > maxHardwareProfileBytes {
		return errors.New("hardware profile exceeds 64 KiB")
	}
	root, err := openDataRoot(dataRoot, true)
	if err != nil {
		return fmt.Errorf("open hardware profile directory: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	// Reject unsafe destinations instead of replacing links or special files.
	existing, openErr := openRegular(int(root.Fd()), HardwareProfileFilename)
	if openErr == nil {
		if err := existing.Close(); err != nil {
			return err
		}
	} else if !errors.Is(openErr, os.ErrNotExist) {
		return fmt.Errorf("open saved hardware profile: %w; move the unsafe entry aside, then run /profile", openErr)
	}
	temp, name, err := privateTemp(root)
	if err != nil {
		return fmt.Errorf("create hardware profile: %w; check directory permissions and free space", err)
	}
	defer func() { err = errors.Join(err, removeTemp(root, name)) }()
	_, writeErr := temp.Write(data)
	if writeErr == nil {
		writeErr = temp.Sync()
	}
	if err := errors.Join(writeErr, temp.Close()); err != nil {
		return fmt.Errorf("save hardware profile: %w; check directory permissions and free space", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := unix.Renameat(int(root.Fd()), name, int(root.Fd()), HardwareProfileFilename); err != nil {
		return fmt.Errorf("replace hardware profile: %w; check directory permissions", err)
	}
	if err := root.Sync(); err != nil {
		return fmt.Errorf("sync hardware profile directory: %w", err)
	}
	return nil
}

func validateHardwareProfile(profile HardwareProfile) error {
	if profile.Schema != 1 {
		return errors.New("unsupported hardware profile schema; run /profile")
	}
	if profile.CapturedAt.IsZero() || strings.TrimSpace(profile.OS) == "" || profile.Hardware == nil || strings.TrimSpace(profile.Hardware.Hostname) == "" || strings.TrimSpace(profile.Hardware.Architecture) == "" {
		return errors.New("hardware profile is missing capture time, OS, hostname, or architecture; run /profile")
	}
	return nil
}
