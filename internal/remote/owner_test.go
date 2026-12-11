package remote

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestIssueAndRotateOwnerKey(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "controller")
	var group sync.WaitGroup
	issued := make(chan string, 2)
	for range 2 {
		group.Go(func() {
			if key, err := IssueOwnerKey(dir, false); err == nil {
				issued <- key
			}
		})
	}
	group.Wait()
	close(issued)
	if len(issued) != 1 {
		t.Fatalf("issued %d keys", len(issued))
	}
	old := <-issued
	check := func(accepted, rejected string) {
		t.Helper()
		verifier, err := LoadOwnerKey(dir)
		if err != nil || !verifier.Accepts(accepted) || verifier.Accepts(rejected) {
			t.Fatalf("credential mismatch, load error %v", err)
		}
	}
	check(old, "")
	next, err := IssueOwnerKey(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	check(next, old)
	if err := os.WriteFile(filepath.Join(dir, "owner.sha256"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOwnerKey(dir); err == nil {
		t.Fatal("accepted incomplete verifier")
	}
}

func TestControllerStateHasOneWriter(t *testing.T) {
	dir := t.TempDir()
	first, err := OpenUsage(dir)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := OpenUsage(dir); err == nil {
		other.Close()
		first.Close()
		t.Fatal("two Controllers own the state directory")
	}
	if _, err := UsageReport(dir); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	restart, err := OpenUsage(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := restart.Close(); err != nil {
		t.Fatal(err)
	}
}
