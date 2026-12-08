package doctor

import (
	"context"
	"testing"

	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
)

func TestManualModelNeedsNoWritableSetupDirectory(t *testing.T) {
	cfg := doctorFixture(t)
	cfg.RuntimeBinary = ""
	// A regular file cannot be used as a writable setup directory.
	layout := setup.Layout{ReleaseRoot: t.TempDir(), DataRoot: cfg.ModelPath}
	report, err := Run(context.Background(), cfg, layout, Agent, Options{Mode: Active})
	if err != nil {
		t.Fatal(err)
	}
	var packageFailed, modelPassed bool
	for _, check := range report.Checks {
		switch check.Name {
		case "managed files":
			packageFailed = check.State == Failed
		case "model file":
			modelPassed = check.State == Passed
		case "data folder":
			t.Errorf("operator-owned model requires writable setup storage: %+v", check)
		}
	}
	if !packageFailed || !modelPassed {
		t.Fatalf("expected missing package and readable model checks: %+v", report)
	}
}
