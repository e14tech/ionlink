package snrtrack

import (
	"math"
	"testing"
)

func TestDefaultConfigAndNew(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.WindowBursts != 3 || cfg.Percentile != 0.20 || cfg.HysteresisDB != 1 || cfg.RecoveryDeltaDB != 3 || cfg.RecoveryBlend != 0.5 {
		t.Fatalf("defaults: %+v", cfg)
	}
	if cfg.MaxAge != 120*12000 {
		t.Fatalf("MaxAge %d", cfg.MaxAge)
	}
	if _, err := New(cfg); err != nil {
		t.Fatal(err)
	}
	bad := []Config{
		{WindowBursts: 0, Percentile: 0.2, RecoveryDeltaDB: 3, RecoveryBlend: 0.5},
		{WindowBursts: 3, Percentile: 0, RecoveryDeltaDB: 3, RecoveryBlend: 0.5},
		{WindowBursts: 3, Percentile: 1, RecoveryDeltaDB: 3, RecoveryBlend: 0.5},
		{WindowBursts: 3, Percentile: 0.2, MaxAge: -1, RecoveryDeltaDB: 3, RecoveryBlend: 0.5},
		{WindowBursts: 3, Percentile: 0.2, HysteresisDB: -0.1, RecoveryDeltaDB: 3, RecoveryBlend: 0.5},
		{WindowBursts: 3, Percentile: 0.2, RecoveryDeltaDB: 0, RecoveryBlend: 0.5},
		{WindowBursts: 3, Percentile: 0.2, RecoveryDeltaDB: 3, RecoveryBlend: 1.1},
		{WindowBursts: 3, Percentile: math.NaN(), RecoveryDeltaDB: 3, RecoveryBlend: 0.5},
	}
	for i, c := range bad {
		if _, err := New(c); err == nil {
			t.Fatalf("case %d: expected error", i)
		}
	}
}

func TestSummarizeMeanPercentileFading(t *testing.T) {
	b := burstSNR(10, true, 0, 2, 4, 6, 8, 10, 12, 14)
	s := Summarize(b)
	if !s.Valid {
		t.Fatal("invalid")
	}
	wantMean := meanLinearDB([]float64{0, 2, 4, 6, 8, 10, 12, 14})
	if math.Abs(s.MeanDB-wantMean) > 1e-9 {
		t.Fatalf("mean %.4f want %.4f", s.MeanDB, wantMean)
	}
	wantLow := percentileDB([]float64{0, 2, 4, 6, 8, 10, 12, 14}, 0.20)
	if math.Abs(s.LowDB-wantLow) > 1e-9 {
		t.Fatalf("low %.4f want %.4f", s.LowDB, wantLow)
	}
	if math.Abs(s.FadingDB-math.Max(0, s.MeanDB-s.LowDB)) > 1e-9 {
		t.Fatalf("fading %.4f", s.FadingDB)
	}
	if s.Recovery || s.GearDB != s.LowDB {
		t.Fatal("Summarize must not enable recovery")
	}

	small := Summarize(burstSNR(1, true, 1, 5, 9))
	// n=3, p*(n-1)=0.4, interpolate 1 and 5 -> 2.6, clamp to second-lowest 5
	if math.Abs(small.LowDB-5) > 1e-9 {
		t.Fatalf("small-n clamp %.4f want 5", small.LowDB)
	}
	one := Summarize(burstSNR(1, true, 7))
	if one.LowDB != 7 {
		t.Fatalf("single reading %v", one.LowDB)
	}

	inv := Burst{End: 1, Clean: true, Frames: []Frame{{Blocks: []Block{
		{SNRDB: 12, Valid: true},
		{SNRDB: 3, Valid: false},
		{SNRDB: 0, Valid: true},
	}}}}
	si := Summarize(inv)
	if si.Blocks != 2 {
		t.Fatalf("blocks %d", si.Blocks)
	}
	if si.MeanDB == 0 && si.LowDB == 0 {
		t.Fatal("0 dB valid block must count")
	}
}

func TestWindowEvictsOldest(t *testing.T) {
	tr := mustTracker(t, DefaultConfig())
	tr.AddBurst(burstSNR(10, true, 1, 1, 1, 1))
	tr.AddBurst(burstSNR(20, true, 2, 2, 2, 2))
	tr.AddBurst(burstSNR(30, true, 3, 3, 3, 3))
	tr.AddBurst(burstSNR(40, true, 10, 10, 10, 10))
	s := tr.Summary(40)
	if s.Bursts != 3 {
		t.Fatalf("bursts %d", s.Bursts)
	}
	if s.LowDB < 2 {
		t.Fatalf("oldest burst was not evicted, low %.2f", s.LowDB)
	}
}

func TestFailedFramesSubstitutionAndMissedBurst(t *testing.T) {
	ok := Burst{
		End:   10,
		Clean: false,
		Frames: []Frame{{
			Failed: true,
			Blocks: []Block{{SNRDB: 8, Valid: true}, {SNRDB: 9, Valid: true}},
		}},
		ThresholdDB:    4,
		ThresholdValid: true,
	}
	s := Summarize(ok)
	if s.Substituted != 0 || s.Blocks != 2 {
		t.Fatalf("valid pilots lost: %+v", s)
	}

	miss := Burst{
		End:            11,
		Clean:          false,
		Frames:         []Frame{{Failed: true}},
		ThresholdDB:    6,
		ThresholdValid: true,
	}
	sm := Summarize(miss)
	if sm.Substituted != 1 || !sm.Valid {
		t.Fatalf("missed frame not substituted: %+v", sm)
	}
	if math.Abs(sm.LowDB-3) > 1e-9 {
		t.Fatalf("substituted %.2f want 3", sm.LowDB)
	}

	mixed := Burst{
		End:   12,
		Clean: false,
		Frames: []Frame{
			{Blocks: []Block{{SNRDB: 12, Valid: true}, {SNRDB: 12, Valid: true}, {SNRDB: 12, Valid: true}}},
			{Failed: true},
		},
		ThresholdValid: false,
	}
	sx := Summarize(mixed)
	if sx.Substituted != 1 {
		t.Fatalf("substituted %d", sx.Substituted)
	}
	if math.Abs(sx.MeanDB-12) > 1e-9 {
		t.Fatalf("substituted leaked into mean %.2f", sx.MeanDB)
	}
	if sx.FadingDB != 0 {
		t.Fatalf("substituted leaked into fading %.2f", sx.FadingDB)
	}
	trMiss := mustTracker(t, DefaultConfig())
	trMiss.AddBurst(burstSNR(10, true, 10, 10, 10, 10))
	trMiss.AddBurst(Burst{End: 20, Frames: []Frame{{Failed: true}, {Failed: true}}})
	ladder := []Gear{
		{Name: "slow", MinDB: -5, BW500: true},
		{Name: "mid", MinDB: 4, BW500: true},
	}
	if ch := trMiss.Choose(ladder, 500, "mid", 20); ch.Gear.Name != "slow" {
		t.Fatalf("fully missed burst should downshift: %+v", ch)
	}

	tr := mustTracker(t, DefaultConfig())
	tr.AddBurst(burstSNR(10, true, 10, 10, 10, 10))
	tr.AddBurst(Burst{End: 20, Frames: []Frame{{Failed: true}, {Failed: true}}})
	s2 := tr.Summary(20)
	if s2.Bursts != 2 || s2.Substituted != 2 {
		t.Fatalf("fully missed burst dropped: %+v", s2)
	}
}

func TestFallbackControlExpiryReset(t *testing.T) {
	tr := mustTracker(t, DefaultConfig())
	tr.AddControl(5, true, 100)
	s := tr.Summary(100)
	if !s.Valid || s.MeanDB != 5 || s.Bursts != 0 {
		t.Fatalf("control-only %+v", s)
	}
	tr.AddBurst(Burst{End: 200, FallbackDB: 7, FallbackValid: true, Frames: []Frame{{}}})
	s = tr.Summary(200)
	if !s.Valid || math.Abs(s.LowDB-7) > 1e-9 {
		t.Fatalf("fallback %+v", s)
	}

	cfg := DefaultConfig()
	cfg.MaxAge = 50
	tr = mustTracker(t, cfg)
	tr.AddBurst(burstSNR(10, true, 4, 4, 4))
	if !tr.Summary(10).Valid {
		t.Fatal("fresh burst invalid")
	}
	if tr.Summary(61).Valid {
		t.Fatal("expired burst still valid")
	}
	tr.AddControl(3, true, 70)
	if !tr.Summary(70).Valid {
		t.Fatal("control after expiry invalid")
	}
	tr.Reset()
	if tr.Summary(70).Valid {
		t.Fatal("reset left state")
	}
}

func TestChooseHysteresisOutlierBandwidthLadder(t *testing.T) {
	ladder := []Gear{
		{Name: "slow", Wire: 9, MinDB: -5, BW500: true, BW2300: true},
		{Name: "mid", Wire: 2, MinDB: 4, BW500: true, BW2300: true},
		{Name: "fast", Wire: 1, MinDB: 12, BW2300: true},
		{Name: "skip", Wire: 0, MinDB: 18, BW2300: true},
	}
	tr := mustTracker(t, DefaultConfig())
	tr.AddBurst(burstSNR(10, true, 6, 6, 6, 6, 6, 6, 6, 6))
	ch := tr.Choose(ladder, 500, "", 10)
	if !ch.Valid || ch.Gear.Name != "mid" {
		t.Fatalf("direct 500: %+v", ch)
	}
	ch = tr.Choose(ladder, 2300, "mid", 10)
	if ch.Gear.Name != "mid" {
		t.Fatalf("hysteresis held? %+v", ch)
	}
	tr.AddBurst(burstSNR(20, true, 14, 14, 14, 14, 14, 14, 14, 14))
	tr.AddBurst(burstSNR(30, true, 14, 14, 14, 14, 14, 14, 14, 14))
	tr.AddBurst(burstSNR(40, true, 14, 14, 14, 14, 14, 14, 14, 14))
	ch = tr.Choose(ladder, 2300, "mid", 40)
	if ch.Gear.Name != "fast" && ch.Gear.Name != "skip" {
		t.Fatalf("upshift %+v", ch)
	}

	tr = mustTracker(t, DefaultConfig())
	tr.AddBurst(burstSNR(10, true, 8, 8, 8, 8, 8, 8, 8, 0))
	ch = tr.Choose(ladder, 500, "mid", 10)
	if ch.Gear.Name != "mid" {
		t.Fatalf("one outlier downshifted: %+v", ch)
	}

	tr = mustTracker(t, DefaultConfig())
	tr.AddBurst(burstSNR(10, true, 8, 8, 8, 8, 8, 8, 0, 0))
	ch = tr.Choose(ladder, 500, "mid", 10)
	if ch.Gear.Name != "slow" {
		t.Fatalf("two low blocks should downshift: %+v", ch)
	}

	if tr.Choose(ladder, 123, "mid", 10).Valid {
		t.Fatal("unsupported bandwidth")
	}
	if tr.Choose(nil, 500, "mid", 10).Valid {
		t.Fatal("empty ladder")
	}

	empty := mustTracker(t, DefaultConfig())
	if empty.Choose(ladder, 500, "mid", 0).Valid {
		t.Fatal("no valid data")
	}

	tr = mustTracker(t, DefaultConfig())
	tr.AddBurst(burstSNR(10, true, 20, 20, 20, 20))
	ch = tr.Choose(ladder, 2300, "slow", 10)
	if ch.Gear.Name != "mid" {
		// 20 dB with hysteresis from slow: mid needs 5, fast 13, skip 19. 20>=19 so skip.
		if ch.Gear.Name != "skip" {
			t.Fatalf("upshift from slow %+v", ch)
		}
	}
}

func TestRecoveryBlendAndStepDown(t *testing.T) {
	ladder := []Gear{
		{Name: "g0", MinDB: -8, BW2300: true},
		{Name: "g1", MinDB: 0, BW2300: true},
		{Name: "g2", MinDB: 6, BW2300: true},
		{Name: "g3", MinDB: 12, BW2300: true},
	}
	low := []float64{1, 1, 1, 1, 1, 1, 1, 1}
	high := []float64{16, 16, 16, 16, 16, 16, 16, 16}

	tr := mustTracker(t, DefaultConfig())
	tr.AddBurst(burstSNR(10, true, low...))
	tr.AddBurst(burstSNR(20, true, low...))
	tr.AddBurst(burstSNR(30, true, high...))
	s := tr.Summary(30)
	if !s.Recovery {
		t.Fatalf("expected recovery: %+v", s)
	}
	ch := tr.Choose(ladder, 2300, "g1", 30)
	if !ch.Recovery || ch.Gear.Name != "g2" {
		t.Fatalf("recovery should climb exactly one gear: %+v", ch)
	}
	ch2 := tr.Choose(ladder, 2300, "g1", 30)
	if ch2.Recovery || ch2.Gear.Name != "g1" {
		t.Fatalf("second Choose climbed again: %+v", ch2)
	}

	// Exact threshold: newest 4 dB, pooled stays near 1 dB, delta default 3.
	tr = mustTracker(t, DefaultConfig())
	tr.AddBurst(burstSNR(10, true, low...))
	tr.AddBurst(burstSNR(20, true, low...))
	edge := []float64{4, 4, 4, 4, 4, 4, 4, 4}
	tr.AddBurst(burstSNR(30, true, edge...))
	s = tr.Summary(30)
	ns := Summarize(burstSNR(30, true, edge...))
	if ns.LowDB-s.LowDB < 3-1e-9 {
		t.Fatalf("setup delta %.3f", ns.LowDB-s.LowDB)
	}
	if !s.Recovery {
		t.Fatal("exact threshold should trigger recovery")
	}

	tr = mustTracker(t, DefaultConfig())
	tr.AddBurst(burstSNR(10, true, low...))
	tr.AddBurst(burstSNR(20, true, low...))
	below := []float64{3.5, 3.5, 3.5, 3.5, 3.5, 3.5, 3.5, 3.5}
	tr.AddBurst(burstSNR(30, true, below...))
	if tr.Summary(30).Recovery {
		t.Fatal("below threshold triggered recovery")
	}

	tr = mustTracker(t, DefaultConfig())
	tr.AddBurst(burstSNR(10, true, low...))
	tr.AddBurst(burstSNR(20, true, low...))
	failed := burstSNR(30, true, high...)
	failed.Clean = false
	failed.Frames[0].Failed = true
	tr.AddBurst(failed)
	if tr.Summary(30).Recovery {
		t.Fatal("failed newest burst recovered")
	}

	cfg := DefaultConfig()
	cfg.DisableRecovery = true
	tr = mustTracker(t, cfg)
	tr.AddBurst(burstSNR(10, true, low...))
	tr.AddBurst(burstSNR(20, true, low...))
	tr.AddBurst(burstSNR(30, true, high...))
	if tr.Summary(30).Recovery {
		t.Fatal("disabled recovery active")
	}

	tr = mustTracker(t, DefaultConfig())
	tr.AddBurst(burstSNR(10, true, high...))
	if tr.Summary(10).Recovery {
		t.Fatal("single burst recovered")
	}

	cfg = DefaultConfig()
	cfg.RecoveryDeltaDB = 8
	tr = mustTracker(t, cfg)
	tr.AddBurst(burstSNR(10, true, low...))
	tr.AddBurst(burstSNR(20, true, low...))
	tr.AddBurst(burstSNR(30, true, []float64{6, 6, 6, 6, 6, 6, 6, 6}...))
	if tr.Summary(30).Recovery {
		t.Fatal("raised delta still triggered")
	}

	cfg = DefaultConfig()
	cfg.RecoveryBlend = 1
	tr = mustTracker(t, cfg)
	tr.AddBurst(burstSNR(10, true, low...))
	tr.AddBurst(burstSNR(20, true, low...))
	tr.AddBurst(burstSNR(30, true, high...))
	s = tr.Summary(30)
	if math.Abs(s.GearDB-16) > 1e-9 {
		t.Fatalf("blend 1 GearDB %.3f want newest 16", s.GearDB)
	}
	cfg.RecoveryBlend = 0.5
	tr = mustTracker(t, cfg)
	tr.AddBurst(burstSNR(10, true, low...))
	tr.AddBurst(burstSNR(20, true, low...))
	tr.AddBurst(burstSNR(30, true, high...))
	s = tr.Summary(30)
	want := s.LowDB + 0.5*(16-s.LowDB)
	if math.Abs(s.GearDB-want) > 1e-9 {
		t.Fatalf("blend 0.5 GearDB %.3f want %.3f", s.GearDB, want)
	}

	// Single valid reading on a fast gear still allows recovery.
	tr = mustTracker(t, DefaultConfig())
	tr.AddBurst(burstSNR(10, true, 1))
	tr.AddBurst(burstSNR(20, true, 1))
	tr.AddBurst(burstSNR(30, true, 16))
	if !tr.Summary(30).Recovery {
		t.Fatal("single-block newest burst should recover")
	}

	// Immediate multi-gear step down.
	tr = mustTracker(t, DefaultConfig())
	tr.AddBurst(burstSNR(10, true, high...))
	tr.AddBurst(burstSNR(20, true, high...))
	tr.AddBurst(burstSNR(30, true, -6, -6, -6, -6, -6, -6, -6, -6))
	ch = tr.Choose(ladder, 2300, "g3", 30)
	if ch.Gear.Name != "g0" {
		t.Fatalf("step down %+v", ch)
	}

	// Unusable newer burst disables recovery for the previous clean burst.
	tr = mustTracker(t, DefaultConfig())
	tr.AddBurst(burstSNR(10, true, low...))
	tr.AddBurst(burstSNR(20, true, high...))
	if !tr.Summary(20).Recovery {
		t.Fatal("setup recovery")
	}
	tr.AddBurst(Burst{End: 30})
	if tr.Summary(30).Recovery {
		t.Fatal("empty newer burst should disable recovery")
	}
}

func TestAddBurstCopiesInput(t *testing.T) {
	tr := mustTracker(t, DefaultConfig())
	b := burstSNR(10, true, 5, 5, 5)
	tr.AddBurst(b)
	b.Frames[0].Blocks[0].SNRDB = 30
	s := tr.Summary(10)
	if s.MeanDB > 6 {
		t.Fatalf("tracker saw caller mutation: %+v", s)
	}
}

func mustTracker(t *testing.T, cfg Config) *Tracker {
	t.Helper()
	tr, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func burstSNR(end int64, clean bool, snr ...float64) Burst {
	blocks := make([]Block, len(snr))
	for i, db := range snr {
		blocks[i] = Block{SNRDB: db, Valid: true, Samples: 3240}
	}
	return Burst{
		End:    end,
		Clean:  clean,
		Frames: []Frame{{Blocks: blocks}},
	}
}
