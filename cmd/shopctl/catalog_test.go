package main

import (
	"bytes"
	"testing"
)

func TestCatalogCLIUsageSafety(t *testing.T) {
	for _, args := range [][]string{{"catalog"}, {"catalog", "import"}, {"catalog", "import", "--source", "x", "--mapping", "y", "--report-dir", "z", "--apply"}, {"catalog", "import", "--source", "x", "--mapping", "y", "--report-dir", "z", "--dry-run=false"}, {"catalog", "import", "--source", "x", "--mapping", "y", "--report-dir", "z", "--apply", "--dry-run", "--expected-plan-hash", "h", "--disposable-target", "t", "--staff-email", "e"}} {
		var stdout, stderr bytes.Buffer
		if code := run(args, bytes.NewBuffer(nil), &stdout, &stderr); code != exitUsage {
			t.Fatalf("unsafe arguments accepted: %v code=%d", args, code)
		}
	}
}
