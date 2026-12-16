package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"golang.org/x/sys/unix"
)

const maxReceiptBytes = 64 * 1024

// errReceiptUnusable marks a setup receipt that setup replaces: it cannot be
// read as a receipt, or it describes another release or model. Setup reuses a
// model file that still verifies.
var errReceiptUnusable = errors.New("setup receipt is not usable")

type receiptModel struct {
	ID            string `json:"id"`
	SizeBytes     int64  `json:"size_bytes"`
	SHA256        string `json:"sha256"`
	ContextTokens int    `json:"context_tokens"`
}
type receipt struct {
	Schema         int           `json:"schema"`
	Version        string        `json:"version"`
	Architecture   string        `json:"architecture"`
	Backend        string        `json:"backend"`
	RuntimeVersion string        `json:"runtime_version"`
	RuntimeCommit  string        `json:"runtime_commit"`
	Files          []ReleaseFile `json:"files"`
	Model          receiptModel  `json:"model"`
	VerifiedAt     time.Time     `json:"verified_at"`
}

func modelRecord(model config.ReleaseModel) receiptModel {
	return receiptModel{model.ID, model.Size, model.SHA256, model.ContextTokens}
}
func receiptName(release Release, model config.ReleaseModel) string {
	name := release.Version + "-" + release.Architecture
	if model.ID != config.ReleaseModels()[0].ID {
		name += "-" + model.ID
	}
	return name + ".json"
}

// ModelFiles returns a read-only snapshot of local copies by release model ID.
// A missing key means the file could not be checked. False means it is absent.
func (l Layout) ModelFiles(ctx context.Context) map[string]bool {
	files := make(map[string]bool)
	root, err := l.ManagedDataRoot()
	if err != nil {
		return files
	}
	l.DataRoot = root
	for _, model := range config.ReleaseModels() {
		if ctx.Err() != nil {
			return nil
		}
		l.model = model
		if found, err := l.HasModelFile(ctx); err == nil {
			files[model.ID] = found
		}
	}
	return files
}

// HasModelFile checks the path and size even if this release has no receipt.
// Only Prepare verifies the contents before reuse.
func (l Layout) HasModelFile(ctx context.Context) (found bool, err error) {
	root, err := openDataRoot(l.DataRoot, false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	err = checkModelFile(ctx, root, l.selectedModel())
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// LoadInstallation resolves prepared paths without network access or writes.
// The caller supplies a release previously verified by LoadRelease. This reader
// checks strict receipt identities and regular-file sizes. Agent startup still
// hashes the model bytes and checks runtime readiness before serving requests.
// Receipt-supplied paths or model addresses are never accepted.
func LoadInstallation(ctx context.Context, layout Layout, release Release) (result Installation, err error) {
	if err := ctx.Err(); err != nil {
		return Installation{}, err
	}
	if err := validateRelease(release); err != nil {
		return Installation{}, fmt.Errorf("invalid release metadata: %w; reinstall the native package", err)
	}
	if err := checkReleaseRoot(layout.ReleaseRoot); err != nil {
		return Installation{}, err
	}
	root, err := openDataRoot(layout.DataRoot, false)
	if err != nil {
		// A missing folder needs only setup, which ErrNotPrepared names.
		return Installation{}, fmt.Errorf("open setup data directory: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	model := layout.selectedModel()
	file, err := openPrepared(root, "installations/"+receiptName(release, model), "setup receipt", model.ID)
	if err != nil {
		return Installation{}, err
	}
	data, readErr := io.ReadAll(io.LimitReader(file, maxReceiptBytes+1))
	if err := errors.Join(readErr, file.Close()); err != nil {
		return Installation{}, fmt.Errorf("%w: %w", errReceiptUnusable, err)
	}
	if len(data) > maxReceiptBytes {
		return Installation{}, fmt.Errorf("%w: it exceeds 64 KiB", errReceiptUnusable)
	}
	if err := strictReceiptJSON(data); err != nil {
		return Installation{}, fmt.Errorf("%w: %w", errReceiptUnusable, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var record receipt
	if err := decoder.Decode(&record); err != nil {
		return Installation{}, fmt.Errorf("%w: %w", errReceiptUnusable, err)
	}
	if record.Schema != 1 || record.Version != release.Version || record.Architecture != release.Architecture || record.Backend != release.Backend || record.RuntimeVersion != release.RuntimeVersion || record.RuntimeCommit != release.RuntimeCommit || !slices.Equal(record.Files, release.Files) || record.Model != modelRecord(model) || record.VerifiedAt.IsZero() {
		return Installation{}, fmt.Errorf("%w: it differs from the installed release or pinned model", errReceiptUnusable)
	}
	if err := checkModelFile(ctx, root, model); err != nil {
		return Installation{}, err
	}
	releaseFD, err := unix.Open(layout.ReleaseRoot, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return Installation{}, fmt.Errorf("open installed release: %w; reinstall the native package", err)
	}
	releaseDir := os.NewFile(uintptr(releaseFD), layout.ReleaseRoot)
	defer func() { err = errors.Join(err, releaseDir.Close()) }()
	for _, entry := range release.Files {
		if entry.Purpose != "runtime" {
			continue
		}
		runtimeFile, err := openRegular(releaseFD, entry.Path)
		if err != nil {
			return Installation{}, fmt.Errorf("open prepared runtime: %w; reinstall the native package", err)
		}
		if err := errors.Join(checkFileSize(ctx, runtimeFile, entry.SizeBytes, true), runtimeFile.Close()); err != nil {
			return Installation{}, fmt.Errorf("check prepared runtime: %w; reinstall the native package", err)
		}
	}
	return installation(layout, release, model), nil
}

func checkModelFile(ctx context.Context, root *os.File, model config.ReleaseModel) error {
	file, err := openPrepared(root, "models/"+model.SHA256+"/model.gguf", "prepared model", model.ID)
	if err != nil {
		return err
	}
	if err := errors.Join(checkFileSize(ctx, file, model.Size, false), file.Close()); err != nil {
		return fmt.Errorf("check prepared model: %w; move it aside, then run %s", err, CommandForModel(model.ID))
	}
	return nil
}

// openPrepared opens a managed file. A missing file needs only setup, which
// ErrNotPrepared names; setup refuses to replace an unsafe entry.
func openPrepared(root *os.File, name, what, modelID string) (*os.File, error) {
	file, err := openRegular(int(root.Fd()), name)
	switch {
	case err == nil:
		return file, nil
	case errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("open %s: %w", what, err)
	}
	return nil, fmt.Errorf("open %s: %w; move it aside, then run %s", what, err, CommandForModel(modelID))
}
func checkFileSize(ctx context.Context, file *os.File, size int64, executable bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() != size {
		return errors.New("file size differs from its verified identity")
	}
	if executable && info.Mode()&0111 == 0 {
		return errors.New("runtime is not executable")
	}
	return nil
}
func saveReceipt(ctx context.Context, dir, staging *os.File, release Release, model config.ReleaseModel) (err error) {
	// Reject an unsafe destination before changing the active receipt.
	existing, openErr := openRegular(int(dir.Fd()), receiptName(release, model))
	if openErr == nil {
		if err := existing.Close(); err != nil {
			return err
		}
	} else if !errors.Is(openErr, os.ErrNotExist) {
		return fmt.Errorf("open active receipt: %w; move the unsafe entry aside, then run setup again", openErr)
	}
	record := receipt{Schema: 1, Version: release.Version, Architecture: release.Architecture, Backend: release.Backend, RuntimeVersion: release.RuntimeVersion, RuntimeCommit: release.RuntimeCommit, Files: release.Files, Model: modelRecord(model), VerifiedAt: time.Now().UTC()}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(data) > maxReceiptBytes {
		return errors.New("setup receipt exceeds 64 KiB")
	}
	temp, name, err := privateTemp(staging)
	if err != nil {
		return fmt.Errorf("create setup receipt: %w; check free space and permissions", err)
	}
	defer func() { err = errors.Join(err, removeTemp(staging, name)) }()
	_, writeErr := temp.Write(data)
	if writeErr == nil {
		writeErr = temp.Sync()
	}
	if err := errors.Join(writeErr, temp.Close()); err != nil {
		return fmt.Errorf("save setup receipt: %w; check free space and permissions", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := unix.Renameat(int(staging.Fd()), name, int(dir.Fd()), receiptName(release, model)); err != nil {
		return fmt.Errorf("activate setup receipt: %w; check directory permissions", err)
	}
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("sync receipt directory: %w", err)
	}
	return nil
}

func strictReceiptJSON(data []byte) error {
	fields := map[string]bool{"schema": true, "version": true, "architecture": true, "backend": true, "runtime_version": true, "runtime_commit": true, "files": true, "path": true, "size_bytes": true, "sha256": true, "purpose": true, "model": true, "id": true, "context_tokens": true, "verified_at": true}
	return strictJSONFields(data, fields)
}
