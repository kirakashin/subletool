package translate

import (
	"math"
	"testing"
)

func TestEstimateMatchesBenchmark(t *testing.T) {
	// The calibration run: 200 lines, 6 196 chars, gpt-6-luna, batch 80, parallel 16
	// → measured 8 047 input / 4 149 output tokens in 14.4 s.
	e := EstimateText(200, 6196, NewOptions("k", "gpt-6-luna", "Русский", 16, 80, nil, 0))
	near := func(got, want, tol float64) bool { return math.Abs(got-want)/want <= tol }
	if !near(float64(e.InputTokens), 8047, 0.25) || !near(float64(e.OutputTokens), 4149, 0.25) {
		t.Errorf("tokens in/out = %d/%d, want ≈8047/4149", e.InputTokens, e.OutputTokens)
	}
	if !near(e.Seconds, 14.4, 0.5) {
		t.Errorf("seconds = %.1f, want ≈14.4", e.Seconds)
	}
	if !e.Priced || e.CostUSD <= 0 || e.CostUSD > 0.01 {
		t.Errorf("cost = %v (priced %v), want a fraction of a cent", e.CostUSD, e.Priced)
	}
}

func TestEstimateUnpricedAndSum(t *testing.T) {
	e := EstimateText(100, 3000, NewOptions("k", "gpt-4o", "Русский", 16, 80, nil, 0))
	if e.Priced || e.CostUSD != 0 || e.InputTokens == 0 {
		t.Errorf("unpriced model: %+v", e)
	}
	a := EstimateText(1000, 30000, NewOptions("k", "gpt-6-luna", "", 16, 80, nil, 0))
	s := Sum([]Estimate{a, a, a}, 3)
	if s.Lines != 3000 || math.Abs(s.Seconds-a.Seconds) > 0.01 || math.Abs(s.CostUSD-3*a.CostUSD) > 1e-9 {
		t.Errorf("sum = %+v", s)
	}
	if one := Sum([]Estimate{a, a, a}, 1); math.Abs(one.Seconds-3*a.Seconds) > 0.01 {
		t.Errorf("sequential files: %.1f s, want %.1f", one.Seconds, 3*a.Seconds)
	}
	if empty := EstimateText(0, 0, NewOptions("k", "gpt-6-luna", "", 1, 1, nil, 0)); empty.InputTokens != 0 {
		t.Error("nothing to translate must cost nothing")
	}
}
