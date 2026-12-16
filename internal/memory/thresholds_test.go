package memory

import "testing"

func TestThresholdsFollowRatiosWithoutCap(t *testing.T) {
	keep, chunk := Thresholds(1_000_000, Ratios{Compact: 0.60, Keep: 0.45})
	if keep != 450_000 || chunk != 150_000 {
		t.Fatalf("1M window: keep=%d chunk=%d, want 450000/150000 (no 128k cap)", keep, chunk)
	}
	keep, chunk = Thresholds(0, DefaultRatios)
	if keep != 54_000 || chunk != 18_000 {
		t.Fatalf("unknown window: keep=%d chunk=%d, want 54000/18000 from the 120k default", keep, chunk)
	}
	keep, chunk = Thresholds(100_000, Ratios{Compact: 0.80, Keep: 0.30})
	if keep != 30_000 || chunk != 50_000 {
		t.Fatalf("custom ratios: keep=%d chunk=%d, want 30000/50000", keep, chunk)
	}
}
