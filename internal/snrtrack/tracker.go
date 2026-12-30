package snrtrack

import (
	"fmt"
	"math"
	"sort"
)

const (
	trackerSampleRate   = 12000
	defaultWindow       = 3
	defaultPercentile   = 0.20
	defaultMaxAgeSec    = 120
	defaultHysteresisDB = 1.0
	defaultRecoveryDB   = 3.0
	defaultBlend        = 0.5
	maxBlocksPerBurst   = 512
	snrFloorDB          = -30.0
	snrCeilDB           = 40.0
	substMarginDB       = 3.0
	smallNClamp         = 3
)

// Config controls the burst window, percentile gear statistic and recovery blend.
type Config struct {
	WindowBursts    int     // default 3
	Percentile      float64 // default 0.20
	MaxAge          int64   // samples; default 120 s
	HysteresisDB    float64 // default 1 dB, provisional
	RecoveryDeltaDB float64 // default 3 dB; newest burst minus pooled percentile
	RecoveryBlend   float64 // default 0.5; GearDB = LowDB + blend*(newest-LowDB)
	DisableRecovery bool    // default false
}

// DefaultConfig returns the provisional tracker defaults.
func DefaultConfig() Config {
	return Config{
		WindowBursts:    defaultWindow,
		Percentile:      defaultPercentile,
		MaxAge:          int64(defaultMaxAgeSec) * trackerSampleRate,
		HysteresisDB:    defaultHysteresisDB,
		RecoveryDeltaDB: defaultRecoveryDB,
		RecoveryBlend:   defaultBlend,
	}
}

// Burst is one received data burst. The caller filters duplicate frames
// and other sessions. Every received data burst counts once.
//
// A fully missed burst with no fallback must still be reported: pass it
// with Failed frames and no valid blocks so the tracker substitutes a low
// reading. Dropping that burst would hide a fade.
type Burst struct {
	End    int64 // absolute sample time at burst end
	Frames []Frame
	Clean  bool // caller: every expected frame arrived and decoded successfully
	// Used when a failed frame has no valid block.
	ThresholdDB    float64
	ThresholdValid bool
	// Existing chirp or FSK control estimate, used only if the burst has no reading at all.
	FallbackDB    float64
	FallbackValid bool
}

// Summary is the pooled statistic over the retained window.
type Summary struct {
	Valid       bool
	MeanDB      float64 // display and wire report
	LowDB       float64 // gear choice
	FadingDB    float64 // max(0, MeanDB-LowDB)
	Blocks      int
	Substituted int
	Bursts      int
	Recovery    bool    // faster recovery is active for the newest burst
	GearDB      float64 // LowDB normally; blended percentile during recovery
}

// Gear is one caller-supplied rung of the active speed ladder.
type Gear struct {
	Name   string // stable waveform name
	Wire   int    // current wire code; never derive order from it
	MinDB  float64
	BW500  bool
	BW2300 bool
}

// Choice is the gear selected from the current summary.
type Choice struct {
	Valid     bool
	Gear      Gear
	Candidate Gear // choice before hysteresis and outlier hold
	Recovery  bool // true if faster recovery caused an upshift
}

type reading struct {
	db          float64
	substituted bool
	fallback    bool
}

type storedBurst struct {
	end         int64
	clean       bool
	readings    []reading
	valid       []float64
	substituted int
	fallback    bool
}

// Tracker keeps a short history of data-burst SNR readings and chooses gears.
type Tracker struct {
	cfg           Config
	bursts        []storedBurst
	ctrlDB        float64
	ctrlValid     bool
	ctrlAt        int64
	recoveryUsed  bool
	newestUnclean bool
	holdGear      string
	holdMinDB     float64
	burstGen      int
	haveChoice    bool
	lastChoice    Choice
	choiceGen     int
	choiceBW      int
	choiceLadder  []Gear
}

// New builds a tracker. Invalid configs are rejected: window < 1,
// percentile outside (0,1), negative age or hysteresis, recovery delta
// <= 0, recovery blend outside [0,1], or any non-finite value.
func New(cfg Config) (*Tracker, error) {
	if cfg.WindowBursts < 1 {
		return nil, fmt.Errorf("snrtrack: WindowBursts must be >= 1")
	}
	if !finite(cfg.Percentile) || cfg.Percentile <= 0 || cfg.Percentile >= 1 {
		return nil, fmt.Errorf("snrtrack: Percentile must be in (0,1)")
	}
	if cfg.MaxAge < 0 {
		return nil, fmt.Errorf("snrtrack: MaxAge must be >= 0")
	}
	if !finite(cfg.HysteresisDB) || cfg.HysteresisDB < 0 {
		return nil, fmt.Errorf("snrtrack: HysteresisDB must be >= 0")
	}
	if !finite(cfg.RecoveryDeltaDB) || cfg.RecoveryDeltaDB <= 0 {
		return nil, fmt.Errorf("snrtrack: RecoveryDeltaDB must be > 0")
	}
	if !finite(cfg.RecoveryBlend) || cfg.RecoveryBlend < 0 || cfg.RecoveryBlend > 1 {
		return nil, fmt.Errorf("snrtrack: RecoveryBlend must be in [0,1]")
	}
	return &Tracker{cfg: cfg}, nil
}

// Summarize computes unweighted statistics for a single burst. Recovery is
// false and GearDB equals LowDB.
func Summarize(b Burst) Summary {
	sb := storeBurst(b)
	return summarizeReadings([]storedBurst{sb}, DefaultConfig().Percentile, false, 0, 0)
}

// AddBurst records one data burst. Inputs are copied. A burst with no
// usable reading is not stored, but it still counts as a newer non-clean
// burst and disables recovery for the previously stored burst.
func (t *Tracker) AddBurst(b Burst) {
	if t == nil {
		return
	}
	t.recoveryUsed = false
	t.haveChoice = false
	t.burstGen++
	sb := storeBurst(b)
	if len(sb.readings) == 0 {
		t.newestUnclean = true
		t.clearHold()
		return
	}
	t.newestUnclean = false
	if !sb.clean {
		t.clearHold()
	}
	t.bursts = append(t.bursts, sb)
	if len(t.bursts) > t.cfg.WindowBursts {
		t.bursts = append([]storedBurst(nil), t.bursts[len(t.bursts)-t.cfg.WindowBursts:]...)
	}
}

// AddControl stores the latest valid control-frame estimate. Control
// frames do not evict data bursts and never trigger recovery.
func (t *Tracker) AddControl(db float64, valid bool, at int64) {
	if t == nil || !valid || !finite(db) {
		return
	}
	t.ctrlDB = clampSNR(db)
	t.ctrlValid = true
	t.ctrlAt = at
}

// Summary returns the pooled statistic at sample clock now.
func (t *Tracker) Summary(now int64) Summary {
	if t == nil {
		return Summary{}
	}
	t.expire(now)
	if len(t.bursts) == 0 {
		if t.ctrlValid && now-t.ctrlAt <= t.cfg.MaxAge {
			db := t.ctrlDB
			return Summary{
				Valid:  true,
				MeanDB: db,
				LowDB:  db,
				GearDB: db,
				Blocks: 1,
			}
		}
		return Summary{}
	}
	newestLow := 0.0
	haveNewest := false
	if len(t.bursts) > 0 {
		ns := summarizeReadings([]storedBurst{t.bursts[len(t.bursts)-1]}, t.cfg.Percentile, false, 0, 0)
		if ns.Valid {
			newestLow = ns.LowDB
			haveNewest = true
		}
	}
	s := summarizeReadings(t.bursts, t.cfg.Percentile, false, 0, 0)
	if !s.Valid {
		return s
	}
	if t.recoveryActive(now) && haveNewest {
		s.Recovery = true
		s.GearDB = blendGear(s.LowDB, newestLow, t.cfg.RecoveryBlend)
	} else {
		s.GearDB = s.LowDB
	}
	return s
}

// Reset clears burst history, control estimates and the recovery flag.
func (t *Tracker) Reset() {
	if t == nil {
		return
	}
	t.bursts = nil
	t.ctrlDB = 0
	t.ctrlValid = false
	t.ctrlAt = 0
	t.recoveryUsed = false
	t.newestUnclean = false
	t.clearHold()
	t.haveChoice = false
	t.burstGen = 0
	t.choiceGen = 0
	t.choiceBW = 0
	t.choiceLadder = nil
}

// Choose selects a gear from the caller-supplied active ladder. ladder is
// ordered from slowest to fastest and already excludes reserved gears.
// Unsupported bandwidths, empty ladders and an invalid summary return an
// invalid choice so the engine can leave the gear unchanged.
func (t *Tracker) Choose(ladder []Gear, bwHz int, current string, now int64) Choice {
	if t == nil {
		return Choice{}
	}
	t.expire(now)
	if bwHz != 500 && bwHz != 2300 {
		return Choice{}
	}
	allowed := filterLadder(ladder, bwHz)
	if len(allowed) == 0 {
		return Choice{}
	}
	if t.reuseRecoveryChoice(ladder, bwHz) {
		return t.lastChoice
	}
	sum := t.Summary(now)
	if !sum.Valid {
		t.haveChoice = false
		return Choice{}
	}
	direct := pickDirect(allowed, sum.LowDB)
	curIdx := indexGear(allowed, current)
	if current == "" || curIdx < 0 {
		out := Choice{Valid: true, Gear: direct, Candidate: direct}
		t.rememberChoice(out, ladder, bwHz)
		return out
	}
	cur := allowed[curIdx]
	holding := t.holdActive(allowed, cur, now)
	normal := cur
	if gearIndex(allowed, direct.Name) > curIdx {
		normal = pickUpshift(allowed, curIdx, sum.LowDB, t.cfg.HysteresisDB)
	} else if gearIndex(allowed, direct.Name) < curIdx {
		if holding {
			normal = cur
		} else if t.allowDownshift(cur, now) {
			normal = direct
		}
	}
	out := Choice{Valid: true, Gear: normal, Candidate: direct}
	if gearIndex(allowed, normal.Name) < curIdx {
		t.rememberChoice(out, ladder, bwHz)
		return out
	}
	if gearIndex(allowed, normal.Name) > curIdx {
		t.rememberChoice(out, ladder, bwHz)
		return out
	}
	if t.recoveryUsed || !sum.Recovery {
		t.rememberChoice(out, ladder, bwHz)
		return out
	}
	if curIdx+1 >= len(allowed) {
		t.rememberChoice(out, ladder, bwHz)
		return out
	}
	next := allowed[curIdx+1]
	if sum.GearDB >= next.MinDB+t.cfg.HysteresisDB {
		out.Gear = next
		out.Recovery = true
		t.recoveryUsed = true
		t.holdGear = next.Name
		t.holdMinDB = next.MinDB
	}
	t.rememberChoice(out, ladder, bwHz)
	return out
}

func (t *Tracker) reuseRecoveryChoice(ladder []Gear, bwHz int) bool {
	if !t.haveChoice || !t.lastChoice.Recovery {
		return false
	}
	if t.choiceGen != t.burstGen || t.choiceBW != bwHz {
		return false
	}
	return sameLadder(t.choiceLadder, ladder)
}

func (t *Tracker) rememberChoice(c Choice, ladder []Gear, bwHz int) {
	if !c.Recovery {
		t.haveChoice = false
		return
	}
	t.lastChoice = c
	t.haveChoice = true
	t.choiceGen = t.burstGen
	t.choiceBW = bwHz
	t.choiceLadder = append([]Gear(nil), ladder...)
}

func sameLadder(a, b []Gear) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (t *Tracker) clearHold() {
	t.holdGear = ""
	t.holdMinDB = 0
}

func (t *Tracker) holdActive(allowed []Gear, cur Gear, now int64) bool {
	if t.holdGear == "" {
		return false
	}
	t.expire(now)
	if t.newestUnclean || len(t.bursts) == 0 {
		t.clearHold()
		return false
	}
	newest := t.bursts[len(t.bursts)-1]
	if !newest.clean || newest.substituted > 0 || newest.fallback || len(newest.valid) < 1 {
		t.clearHold()
		return false
	}
	ns := summarizeReadings([]storedBurst{newest}, t.cfg.Percentile, false, 0, 0)
	if !ns.Valid || ns.LowDB < cur.MinDB {
		t.clearHold()
		return false
	}
	pool := summarizeReadings(t.bursts, t.cfg.Percentile, false, 0, 0)
	if pool.Valid && pool.LowDB >= t.holdMinDB {
		t.clearHold()
		return false
	}
	if indexGear(allowed, t.holdGear) < 0 {
		t.clearHold()
		return false
	}
	return true
}

func (t *Tracker) expire(now int64) {
	if len(t.bursts) == 0 {
		return
	}
	kept := t.bursts[:0]
	for _, b := range t.bursts {
		if now-b.end > t.cfg.MaxAge {
			continue
		}
		kept = append(kept, b)
	}
	if len(kept) == 0 {
		t.bursts = nil
		t.clearHold()
		t.haveChoice = false
		return
	}
	if len(kept) != len(t.bursts) {
		t.bursts = append([]storedBurst(nil), kept...)
		t.clearHold()
		t.haveChoice = false
	}
}

func (t *Tracker) recoveryActive(now int64) bool {
	if t.cfg.DisableRecovery || t.newestUnclean {
		return false
	}
	t.expire(now)
	if len(t.bursts) < 2 {
		return false
	}
	newest := t.bursts[len(t.bursts)-1]
	if !newest.clean || newest.substituted > 0 || newest.fallback || len(newest.valid) < 1 {
		return false
	}
	ns := summarizeReadings([]storedBurst{newest}, t.cfg.Percentile, false, 0, 0)
	pool := summarizeReadings(t.bursts, t.cfg.Percentile, false, 0, 0)
	if !ns.Valid || !pool.Valid {
		return false
	}
	return ns.LowDB-pool.LowDB >= t.cfg.RecoveryDeltaDB
}

func (t *Tracker) allowDownshift(cur Gear, now int64) bool {
	t.expire(now)
	if len(t.bursts) == 0 {
		// Control-only summaries have no block readings to apply the
		// two-low-block rule. A lower control estimate may step down.
		return true
	}
	low := 0
	subst := false
	for _, b := range t.bursts {
		for _, r := range b.readings {
			if r.substituted {
				subst = true
			}
			if r.db < cur.MinDB {
				low++
			}
		}
	}
	return subst || low >= 2
}

func storeBurst(b Burst) storedBurst {
	sb := storedBurst{end: b.End, clean: b.Clean}
	frames := copyFrames(b.Frames)
	var blocks []Block
	for _, f := range frames {
		blocks = append(blocks, f.Blocks...)
	}
	if len(blocks) > maxBlocksPerBurst {
		blocks = blocks[len(blocks)-maxBlocksPerBurst:]
	}
	// Re-associate capped blocks with frames from the end so a failed
	// frame still sees its own remaining valid pilots when possible.
	remain := maxBlocksPerBurst
	capped := make([]Frame, len(frames))
	for i := len(frames) - 1; i >= 0; i-- {
		capped[i] = frames[i]
		n := len(frames[i].Blocks)
		if n > remain {
			capped[i].Blocks = append([]Block(nil), frames[i].Blocks[n-remain:]...)
			remain = 0
		} else {
			remain -= n
		}
		if remain == 0 && i > 0 {
			for j := 0; j < i; j++ {
				capped[j] = Frame{Failed: frames[j].Failed, ExpectedBlocks: frames[j].ExpectedBlocks}
			}
			break
		}
	}

	anyFailed := false
	for _, f := range capped {
		if f.Failed {
			anyFailed = true
		}
		validHere := 0
		for _, blk := range f.Blocks {
			if !blk.Valid || !finite(blk.SNRDB) {
				continue
			}
			db := clampSNR(blk.SNRDB)
			sb.valid = append(sb.valid, db)
			sb.readings = append(sb.readings, reading{db: db})
			validHere++
		}
		if f.Failed && validHere == 0 {
			db := snrFloorDB
			if b.ThresholdValid && finite(b.ThresholdDB) {
				db = clampSNR(b.ThresholdDB - substMarginDB)
			}
			n := f.ExpectedBlocks
			if n < 1 {
				n = 1
			}
			if n > maxBlocksPerBurst {
				n = maxBlocksPerBurst
			}
			for i := 0; i < n; i++ {
				sb.readings = append(sb.readings, reading{db: db, substituted: true})
				sb.substituted++
			}
		}
	}
	if len(sb.readings) > maxBlocksPerBurst {
		sb.readings = append([]reading(nil), sb.readings[len(sb.readings)-maxBlocksPerBurst:]...)
		sb.valid = sb.valid[:0]
		sb.substituted = 0
		for _, r := range sb.readings {
			if r.substituted {
				sb.substituted++
				continue
			}
			if !r.fallback {
				sb.valid = append(sb.valid, r.db)
			}
		}
	}
	if anyFailed {
		sb.clean = false
	}
	if len(sb.readings) == 0 && b.FallbackValid && finite(b.FallbackDB) {
		db := clampSNR(b.FallbackDB)
		sb.readings = append(sb.readings, reading{db: db, fallback: true})
		sb.fallback = true
		sb.clean = false
	}
	if len(capped) == 0 {
		sb.clean = false
	}
	if len(sb.valid) < 1 {
		sb.clean = false
	}
	return sb
}

func copyFrames(in []Frame) []Frame {
	if in == nil {
		return nil
	}
	out := make([]Frame, len(in))
	for i, f := range in {
		out[i] = Frame{Failed: f.Failed, ExpectedBlocks: f.ExpectedBlocks}
		if f.Blocks != nil {
			out[i].Blocks = append([]Block(nil), f.Blocks...)
		}
	}
	return out
}

func summarizeReadings(bursts []storedBurst, percentile float64, recovery bool, newestLow, blend float64) Summary {
	var gear []reading
	var gearDB []float64
	var valid []float64
	subst := 0
	blocks := 0
	for _, b := range bursts {
		for _, r := range b.readings {
			gear = append(gear, r)
			gearDB = append(gearDB, r.db)
			if r.substituted {
				subst++
				continue
			}
			if r.fallback {
				continue
			}
			valid = append(valid, r.db)
			blocks++
		}
	}
	if len(gear) == 0 {
		return Summary{}
	}
	low := percentileReadings(gear, percentile)
	meanSrc := valid
	if len(meanSrc) == 0 {
		// No decoded block remains: fall back to the gear readings so a
		// substituted or fallback-only burst can still be reported.
		meanSrc = gearDB
	}
	mean := meanLinearDB(meanSrc)
	fadeSrc := valid
	fadeLow := low
	if len(fadeSrc) > 0 {
		fadeLow = percentileDB(fadeSrc, percentile)
		mean = meanLinearDB(fadeSrc)
	}
	fading := mean - fadeLow
	if fading < 0 {
		fading = 0
	}
	s := Summary{
		Valid:       true,
		MeanDB:      mean,
		LowDB:       low,
		FadingDB:    fading,
		Blocks:      blocks,
		Substituted: subst,
		Bursts:      len(bursts),
		GearDB:      low,
	}
	if recovery {
		s.Recovery = true
		s.GearDB = blendGear(low, newestLow, blend)
	}
	return s
}

func percentileDB(vals []float64, p float64) float64 {
	rs := make([]reading, len(vals))
	for i, db := range vals {
		rs[i] = reading{db: db}
	}
	return percentileReadings(rs, p)
}

func percentileReadings(vals []reading, p float64) float64 {
	n := len(vals)
	if n == 0 {
		return 0
	}
	cp := append([]reading(nil), vals...)
	sort.Slice(cp, func(i, j int) bool { return cp[i].db < cp[j].db })
	sorted := make([]float64, n)
	for i, r := range cp {
		sorted[i] = r.db
	}
	if n == 1 {
		return sorted[0]
	}
	idx := p * float64(n-1)
	i := int(idx)
	var v float64
	if i >= n-1 {
		v = sorted[n-1]
	} else {
		frac := idx - float64(i)
		v = sorted[i]*(1-frac) + sorted[i+1]*frac
	}
	if cp[0].substituted {
		return v
	}
	return clampSmallN(sorted, v)
}

func clampSmallN(sorted []float64, v float64) float64 {
	if len(sorted) >= smallNClamp && v < sorted[1] {
		return sorted[1]
	}
	return v
}

func meanLinearDB(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	var sum float64
	for _, db := range vals {
		sum += math.Pow(10, db/10)
	}
	return 10 * math.Log10(sum/float64(len(vals)))
}

func blendGear(low, newest, blend float64) float64 {
	g := low + blend*(newest-low)
	if g < low {
		return low
	}
	return g
}

func filterLadder(ladder []Gear, bwHz int) []Gear {
	var out []Gear
	for _, g := range ladder {
		if bwHz == 500 && g.BW500 {
			out = append(out, g)
		}
		if bwHz == 2300 && g.BW2300 {
			out = append(out, g)
		}
	}
	return out
}

func pickDirect(allowed []Gear, low float64) Gear {
	choice := allowed[0]
	for _, g := range allowed {
		if g.MinDB <= low {
			choice = g
		}
	}
	return choice
}

func pickUpshift(allowed []Gear, curIdx int, low, hyst float64) Gear {
	choice := allowed[curIdx]
	for i := curIdx + 1; i < len(allowed); i++ {
		if low >= allowed[i].MinDB+hyst {
			choice = allowed[i]
		}
	}
	return choice
}

func indexGear(allowed []Gear, name string) int {
	for i, g := range allowed {
		if g.Name == name {
			return i
		}
	}
	return -1
}

func gearIndex(allowed []Gear, name string) int {
	return indexGear(allowed, name)
}

func clampSNR(db float64) float64 {
	if db < snrFloorDB {
		return snrFloorDB
	}
	if db > snrCeilDB {
		return snrCeilDB
	}
	return db
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}
