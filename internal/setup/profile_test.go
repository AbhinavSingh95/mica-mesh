package setup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"golang.org/x/sys/unix"
)

func profileFixture() HardwareProfile {
	return HardwareProfile{Schema: 1, CapturedAt: time.Date(2026, 10, 28, 1, 2, 3, 0, time.UTC), OS: "darwin", Hardware: &meshv1.HardwareInfo{Hostname: "test-mac", Architecture: "arm64"}}
}
func TestHardwareProfileRoundTrip(t *testing.T) {
	for _, known := range []bool{false, true} {
		t.Run(map[bool]string{false: "unknown_optional", true: "known_optional"}[known], func(t *testing.T) {
			root := filepath.Join(canonicalTempDir(t), "data")
			want := profileFixture()
			if known {
				cpu := "CPU"
				cores := uint32(8)
				ram := uint64(1024)
				gpu := "GPU"
				unified := false
				want.Hardware.Cpu = &cpu
				want.Hardware.CpuCores = &cores
				want.Hardware.RamBytes = &ram
				want.Hardware.Gpu = &gpu
				want.Hardware.GpuMemoryBytes = &ram
				want.Hardware.UnifiedMemory = &unified
				want.MetalBudgetBytes = 3840 << 20
			}
			if err := SaveHardwareProfile(context.Background(), root, want); err != nil {
				t.Fatal(err)
			}
			got, err := LoadHardwareProfile(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v, want %+v", got, want)
			}
			info, err := os.Stat(filepath.Join(root, HardwareProfileFilename))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0600 {
				t.Fatalf("mode %o", info.Mode().Perm())
			}
			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Fatalf("unexpected files: %v", entries)
			}
		})
	}
}
func TestHardwareProfileMissingLoadIsReadOnly(t *testing.T) {
	root := filepath.Join(canonicalTempDir(t), "absent")
	if _, err := LoadHardwareProfile(context.Background(), root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing error: %v", err)
	}
	requireAbsent(t, root)
}
func TestHardwareProfileRejectsInvalidInput(t *testing.T) {
	valid, _ := json.Marshal(profileFixture())
	for _, kind := range []string{"malformed", "unknown", "nested_unknown", "duplicate", "trailing", "schema", "oversized", "null", "missing_time", "missing_os", "missing_architecture", "missing_hostname"} {
		t.Run(kind, func(t *testing.T) {
			root := canonicalTempDir(t)
			data := append([]byte(nil), valid...)
			switch kind {
			case "malformed":
				data = []byte(`{`)
			case "unknown":
				data = append([]byte(`{"extra":1,`), data[1:]...)
			case "nested_unknown":
				data = []byte(strings.Replace(string(data), `"hostname":`, `"extra":1,"hostname":`, 1))
			case "duplicate":
				data = append([]byte(`{"schema":1,`), data[1:]...)
			case "trailing":
				data = append(data, []byte(` {}`)...)
			case "schema":
				data = []byte(strings.Replace(string(data), `"schema":1`, `"schema":2`, 1))
			case "oversized":
				data = append(data, []byte(strings.Repeat(" ", 65537))...)
			case "null":
				data = []byte(strings.Replace(string(data), `"os":"darwin"`, `"os":null`, 1))
			default:
				p := profileFixture()
				switch kind {
				case "missing_time":
					p.CapturedAt = time.Time{}
				case "missing_os":
					p.OS = ""
				case "missing_architecture":
					p.Hardware.Architecture = ""
				case "missing_hostname":
					p.Hardware.Hostname = ""
				}
				data, _ = json.Marshal(p)
			}
			if err := os.WriteFile(filepath.Join(root, HardwareProfileFilename), data, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadHardwareProfile(context.Background(), root); err == nil {
				t.Fatal("accepted invalid profile")
			}
		})
	}
}
func TestHardwareProfileRejectsUnsafeFiles(t *testing.T) {
	for _, kind := range []string{"directory", "symlink", "hardlink", "fifo"} {
		t.Run(kind, func(t *testing.T) {
			root := canonicalTempDir(t)
			name := filepath.Join(root, HardwareProfileFilename)
			outside := filepath.Join(canonicalTempDir(t), "outside")
			if err := os.WriteFile(outside, []byte("untouched"), 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			switch kind {
			case "directory":
				err = os.Mkdir(name, 0700)
			case "symlink":
				err = os.Symlink(outside, name)
			case "hardlink":
				err = os.Link(outside, name)
			case "fifo":
				err = unix.Mkfifo(name, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := LoadHardwareProfile(context.Background(), root); err == nil {
				t.Fatal("loaded unsafe file")
			}
			if err := SaveHardwareProfile(context.Background(), root, profileFixture()); err == nil {
				t.Fatal("replaced unsafe file")
			}
			data, err := os.ReadFile(outside)
			if err != nil || string(data) != "untouched" {
				t.Fatalf("outside changed: %q %v", data, err)
			}
		})
	}
}
func TestHardwareProfileReplacementAndFailurePreservation(t *testing.T) {
	root := canonicalTempDir(t)
	p := profileFixture()
	ctx := context.Background()
	if err := SaveHardwareProfile(ctx, root, p); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(root, HardwareProfileFilename)
	before, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := SaveHardwareProfile(canceled, root, p); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled error: %v", err)
	}
	invalid := p
	invalid.Schema = 2
	if err := SaveHardwareProfile(ctx, root, invalid); err == nil {
		t.Fatal("saved invalid profile")
	}
	got, err := LoadHardwareProfile(ctx, root)
	if err != nil || !reflect.DeepEqual(got, p) {
		t.Fatalf("previous profile changed: %+v %v", got, err)
	}
	p.Hardware.Hostname = "replacement"
	if err := SaveHardwareProfile(ctx, root, p); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(before, after) {
		t.Fatal("replacement was not atomic")
	}
	got, err = LoadHardwareProfile(ctx, root)
	if err != nil || !reflect.DeepEqual(got, p) {
		t.Fatalf("replacement: %+v %v", got, err)
	}
}

func TestHardwareProfileRejectsInvalidSaveWithoutChanges(t *testing.T) {
	for _, kind := range []string{"schema", "hardware", "time", "os", "architecture", "hostname", "oversized"} {
		t.Run(kind, func(t *testing.T) {
			root := canonicalTempDir(t)
			valid := profileFixture()
			ctx := context.Background()
			if err := SaveHardwareProfile(ctx, root, valid); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, HardwareProfileFilename)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			invalid := profileFixture()
			switch kind {
			case "schema":
				invalid.Schema = 2
			case "hardware":
				invalid.Hardware = nil
			case "time":
				invalid.CapturedAt = time.Time{}
			case "os":
				invalid.OS = ""
			case "architecture":
				invalid.Hardware.Architecture = ""
			case "hostname":
				invalid.Hardware.Hostname = ""
			case "oversized":
				invalid.Hardware.Hostname = strings.Repeat("x", 65537)
			}
			if err := SaveHardwareProfile(ctx, root, invalid); err == nil {
				t.Fatal("saved invalid profile")
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Fatal("failed save changed previous record")
			}
			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Fatalf("temporary files remain: %v", entries)
			}
		})
	}
}
func TestHardwareProfileCanceledLoad(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	root := filepath.Join(canonicalTempDir(t), "absent")
	if _, err := LoadHardwareProfile(ctx, root); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled load: %v", err)
	}
	requireAbsent(t, root)
}
