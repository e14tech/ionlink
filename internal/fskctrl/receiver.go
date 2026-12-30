package fskctrl

const (
	rxRetainSeconds = 12
	rxRetainSamples = rxRetainSeconds * SampleRate
	rxSpecWindows   = rxRetainSamples / coarseHop
)

// EventKind classifies a streaming receiver notification.
type EventKind int

const (
	EventArriving  EventKind = iota // start sync group seen; a frame may be coming
	EventCancelled                  // an arriving candidate did not hold up
	EventFrame                      // a CRC-good frame decoded
)

func (k EventKind) String() string {
	switch k {
	case EventArriving:
		return "arriving"
	case EventCancelled:
		return "cancelled"
	case EventFrame:
		return "frame"
	default:
		return "unknown"
	}
}

// Event is one streaming-receiver notification. Sample indices are absolute
// counts of samples fed since NewReceiver, starting at 0.
type Event struct {
	Kind        EventKind
	Length      Length
	Start       int
	ExpectedEnd int
	FreqHz      float64
	Score       float64
	SNRDB       float64
	SNRValid    bool
	Result      Result
}

type specRow struct {
	start int
	e     [][NTones]float32
}

type startRec struct {
	start      int
	shortScore float64
	shortCFO   int
	longScore  float64
	longCFO    int
	ready      bool
	decided    bool
}

type frameScoreRec struct {
	start   int
	score   float64
	cfo     int
	ready   bool
	decided bool
}

type candidate struct {
	start      int
	freq       float64
	length     Length
	score      float64
	tryShort   bool
	tryLong    bool
	laterEnd   int
	arriving   bool
	cancelled  bool
	framed     bool
	middleDone bool
	shortTried bool
	longTried  bool
	closed     bool
}

type heardFrame struct {
	length Length
	start  int
	score  float64
}

type timedArm struct {
	active        bool
	expectedStart int
	shortDone     bool
	longDone      bool
}

// Receiver is a streaming slow-FSK control decoder.
type Receiver struct {
	nfed    int
	samples []float64
	spec    []specRow
	bank    *specBank
	winBuf  []float64
	scratch []float64

	starts []startRec
	shortF []frameScoreRec
	longF  []frameScoreRec

	nextStartScore int
	nextStartPeak  int
	nextShortScore int
	nextShortPeak  int
	nextLongScore  int
	nextLongPeak   int

	cands    []*candidate
	heard    []heardFrame
	arriving []heardFrame
	cancels  []heardFrame

	timed timedArm
	flush bool

	events []Event
}

// NewReceiver allocates a streaming receiver with bounded ring buffers.
func NewReceiver() *Receiver {
	r := &Receiver{
		samples: make([]float64, rxRetainSamples),
		spec:    make([]specRow, rxSpecWindows),
		bank:    newSpecBank(),
		winBuf:  make([]float64, SymSamp),
		starts:  make([]startRec, rxSpecWindows),
		shortF:  make([]frameScoreRec, rxSpecWindows),
		longF:   make([]frameScoreRec, rxSpecWindows),
	}
	nCFO := r.bank.nCFO
	for i := range r.spec {
		r.spec[i].start = -1
		r.spec[i].e = make([][NTones]float32, nCFO)
	}
	return r
}

func (r *Receiver) sampleCap() int { return len(r.samples) }
func (r *Receiver) specCap() int   { return len(r.spec) }

// Feed appends the next audio chunk and returns events that became known.
func (r *Receiver) Feed(chunk []float64) []Event {
	r.events = r.events[:0]
	r.flush = false
	for _, x := range chunk {
		r.push(x)
	}
	r.trimHeard()
	return r.takeEvents()
}

// Flush ends the stream, finishing fully received candidates and cancelling the rest.
func (r *Receiver) Flush() []Event {
	r.events = r.events[:0]
	r.flush = true
	r.maybeStartNotices()
	r.maybeIdleSearch()
	r.maybeCandidates()
	r.maybeTimed()
	for _, c := range r.cands {
		if c.closed {
			continue
		}
		r.finishCandidate(c, true)
	}
	if r.timed.active {
		r.flushTimed()
		r.timed.active = false
	}
	r.trimHeard()
	r.flush = false
	return r.takeEvents()
}

// ArmTimedReply looks for one reply near expectedStart for both lengths.
func (r *Receiver) ArmTimedReply(expectedStart int) {
	r.timed = timedArm{active: true, expectedStart: expectedStart}
}

// DisarmTimedReply leaves timed-reply mode.
func (r *Receiver) DisarmTimedReply() {
	r.timed = timedArm{}
}

func (r *Receiver) takeEvents() []Event {
	if len(r.events) == 0 {
		return nil
	}
	out := make([]Event, len(r.events))
	copy(out, r.events)
	return out
}

func (r *Receiver) push(x float64) {
	r.samples[r.nfed%len(r.samples)] = x
	r.nfed++
	if r.nfed >= SymSamp && (r.nfed-SymSamp)%coarseHop == 0 {
		r.computeWindow(r.nfed - SymSamp)
		r.maybeStartNotices()
		r.maybeIdleSearch()
	}
	r.maybeCandidates()
	r.maybeTimed()
}

func (r *Receiver) computeWindow(start int) {
	if !r.copyAbs(start, SymSamp, r.winBuf) {
		return
	}
	row := &r.spec[(start/coarseHop)%len(r.spec)]
	row.start = start
	r.bank.windowNorm(r.winBuf, row.e)
}

func (r *Receiver) copyAbs(start, n int, dst []float64) bool {
	if n <= 0 {
		return true
	}
	if start < 0 || start+n > r.nfed || n > len(dst) {
		return false
	}
	oldest := r.nfed - len(r.samples)
	if oldest < 0 {
		oldest = 0
	}
	if start < oldest {
		return false
	}
	capn := len(r.samples)
	for i := 0; i < n; i++ {
		dst[i] = r.samples[(start+i)%capn]
	}
	return true
}

func (r *Receiver) linearize(start, n int) []float64 {
	if start < 0 || n <= 0 || start+n > r.nfed {
		return nil
	}
	if cap(r.scratch) < n {
		r.scratch = make([]float64, n)
	}
	buf := r.scratch[:n]
	if !r.copyAbs(start, n, buf) {
		return nil
	}
	return buf
}

func (r *Receiver) specEnergy(winStart, cfoIdx, tone int) (float64, bool) {
	if winStart < 0 || winStart%coarseHop != 0 || cfoIdx < 0 || cfoIdx >= r.bank.nCFO {
		return 0, false
	}
	row := r.spec[(winStart/coarseHop)%len(r.spec)]
	if row.start != winStart {
		return 0, false
	}
	return float64(row.e[cfoIdx][tone]), true
}

func (r *Receiver) specGroupsScore(start, cfoIdx int, groups []syncGroup) float64 {
	var sum float64
	n := 0
	for _, g := range groups {
		for i, tone := range g.tones {
			e, ok := r.specEnergy(start+(g.pos+i)*SymSamp, cfoIdx, tone)
			if !ok {
				return 0
			}
			sum += e
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

func (r *Receiver) bestStartScore(start int, length Length) (float64, int) {
	groups := []syncGroup{syncGroups(length)[0]}
	best := 0.0
	bestCFO := 0
	for ci := range r.bank.cfos {
		sc := r.specGroupsScore(start, ci, groups)
		if sc > best {
			best = sc
			bestCFO = ci
		}
	}
	return best, bestCFO
}

func (r *Receiver) bestFullScore(start int, length Length) (float64, int) {
	groups := syncGroups(length)
	best := 0.0
	bestCFO := 0
	for ci := range r.bank.cfos {
		sc := r.specGroupsScore(start, ci, groups)
		if sc > best {
			best = sc
			bestCFO = ci
		}
	}
	return best, bestCFO
}

func (r *Receiver) startSlot(start int) *startRec {
	return &r.starts[(start/coarseHop)%len(r.starts)]
}

func (r *Receiver) frameSlot(start int, length Length) *frameScoreRec {
	if length == LengthLong {
		return &r.longF[(start/coarseHop)%len(r.longF)]
	}
	return &r.shortF[(start/coarseHop)%len(r.shortF)]
}

func (r *Receiver) maybeStartNotices() {
	scoreLimit := r.nfed - startGroupSamples
	for start := r.nextStartScore; start <= scoreLimit; start += coarseHop {
		if start+startGroupSamples > r.nfed {
			break
		}
		ss, sci := r.bestStartScore(start, LengthShort)
		ls, lci := r.bestStartScore(start, LengthLong)
		*r.startSlot(start) = startRec{start: start, shortScore: ss, shortCFO: sci, longScore: ls, longCFO: lci, ready: true}
		r.nextStartScore = start + coarseHop
	}
	peakLimit := scoreLimit
	if !r.flush {
		peakLimit -= arrivingLookahead
	}
	for start := r.nextStartPeak; start <= peakLimit; start += coarseHop {
		slot := r.startSlot(start)
		if !slot.ready || slot.start != start {
			break
		}
		if !slot.decided {
			slot.decided = true
			r.considerArriving(start)
		}
		r.nextStartPeak = start + coarseHop
	}
}

func (r *Receiver) startScoreAt(start int, length Length) (float64, int, bool) {
	if start < 0 || start%coarseHop != 0 {
		return 0, 0, false
	}
	slot := r.startSlot(start)
	if !slot.ready || slot.start != start {
		return 0, 0, false
	}
	if length == LengthLong {
		return slot.longScore, slot.longCFO, true
	}
	return slot.shortScore, slot.shortCFO, true
}

func (r *Receiver) considerArriving(start int) {
	shortPeak := r.isStartPeak(start, LengthShort)
	longPeak := r.isStartPeak(start, LengthLong)
	if !shortPeak && !longPeak {
		return
	}
	ss, sci, _ := r.startScoreAt(start, LengthShort)
	ls, lci, _ := r.startScoreAt(start, LengthLong)

	length := LengthShort
	cfoIdx := sci
	tryShort, tryLong := shortPeak, longPeak
	if longPeak && (!shortPeak || ls/startMinScoreLong > ss/startMinScoreShort) {
		length = LengthLong
		cfoIdx = lci
	}
	if shortPeak && longPeak {
		tryShort, tryLong = true, true
	}

	peakScore := ss
	if length == LengthLong {
		peakScore = ls
	}
	// Merge with a nearby opposite-length peak already recorded.
	if r.nearArriving(start) || r.suppressArriving(start, length, peakScore) {
		return
	}

	refStart, refCFO, refScore := r.refineStartGroup(start, r.bank.cfos[cfoIdx], length)
	later := refStart + length.Samples()
	if tryShort && tryLong {
		if end := refStart + LongSamples; end > later {
			later = end
		}
	}
	c := &candidate{
		start:    refStart,
		freq:     refCFO,
		length:   length,
		score:    refScore,
		tryShort: tryShort || length == LengthShort,
		tryLong:  tryLong || length == LengthLong,
		laterEnd: later,
		arriving: true,
	}
	if tryShort && !tryLong {
		c.tryLong = false
		c.laterEnd = refStart + ShortSamples
	}
	if tryLong && !tryShort {
		c.tryShort = false
		c.laterEnd = refStart + LongSamples
	}
	r.cands = append(r.cands, c)
	r.arriving = append(r.arriving, heardFrame{length: length, start: refStart})
	r.events = append(r.events, Event{
		Kind:        EventArriving,
		Length:      length,
		Start:       refStart,
		ExpectedEnd: refStart + length.Samples(),
		FreqHz:      refCFO,
		Score:       refScore,
	})
}

func (r *Receiver) isStartPeak(start int, length Length) bool {
	sc, _, ok := r.startScoreAt(start, length)
	if !ok || sc < startMinScore(length) {
		return false
	}
	for dt := coarseHop; dt <= arrivingLookahead; dt += coarseHop {
		left, _, lok := r.startScoreAt(start-dt, length)
		if lok && sc+1e-9 < left {
			return false
		}
		right, _, rok := r.startScoreAt(start+dt, length)
		if rok && sc+1e-9 < right {
			return false
		}
		if !rok && !r.flush && dt == coarseHop {
			return false
		}
	}
	return true
}

func (r *Receiver) nearArriving(start int) bool {
	for _, h := range r.arriving {
		if absInt(h.start-start) <= startGroupSamples {
			return true
		}
	}
	for _, c := range r.cands {
		if absInt(c.start-start) <= startGroupSamples {
			return true
		}
	}
	return false
}

func (r *Receiver) suppressArriving(start int, length Length, score float64) bool {
	for _, h := range r.heard {
		end := h.start + h.length.Samples()
		if start >= h.start && start < end {
			return true
		}
	}
	ratio := score / startMinScore(length)
	for _, c := range r.cands {
		if c.closed {
			continue
		}
		if absInt(c.start-start) <= sameFrameSamples {
			continue
		}
		if start >= c.start && start < c.laterEnd {
			candRatio := c.score / startMinScore(c.length)
			if ratio < candRatio {
				return true
			}
		}
	}
	return false
}

func (r *Receiver) refineStartGroup(coarseStart int, coarseCFO float64, length Length) (int, float64, float64) {
	need := startGroupSamples
	lo := coarseStart - refineTimeSpan
	hi := coarseStart + refineTimeSpan
	if lo < 0 {
		lo = 0
	}
	lin0 := lo
	linN := (hi + need) - lin0
	if lin0+linN > r.nfed {
		linN = r.nfed - lin0
	}
	buf := r.linearize(lin0, linN)
	if buf == nil {
		return coarseStart, coarseCFO, 0
	}
	score0, _, _ := r.startScoreAt(coarseStart, length)
	st, cfo, sc := refineGroups(buf, coarseStart-lin0, coarseCFO, score0, need, lo-lin0, hi-lin0, []syncGroup{syncGroups(length)[0]})
	return st + lin0, cfo, sc
}

func (r *Receiver) maybeIdleSearch() {
	r.searchLength(LengthShort)
	r.searchLength(LengthLong)
}

func (r *Receiver) searchLength(length Length) {
	need := length.Samples()
	nextScore := &r.nextShortScore
	nextPeak := &r.nextShortPeak
	if length == LengthLong {
		nextScore = &r.nextLongScore
		nextPeak = &r.nextLongPeak
	}
	scoreLimit := r.nfed - need
	for start := *nextScore; start <= scoreLimit; start += coarseHop {
		if start+need > r.nfed {
			break
		}
		sc, ci := r.bestFullScore(start, length)
		*r.frameSlot(start, length) = frameScoreRec{start: start, score: sc, cfo: ci, ready: true}
		*nextScore = start + coarseHop
	}
	peakLimit := scoreLimit
	if !r.flush {
		peakLimit -= arrivingLookahead
	}
	minScore := detectMinScore(length)
	for start := *nextPeak; start <= peakLimit; start += coarseHop {
		slot := r.frameSlot(start, length)
		if !slot.ready || slot.start != start {
			break
		}
		if !slot.decided {
			slot.decided = true
			r.considerIdlePeak(start, length, minScore)
		}
		*nextPeak = start + coarseHop
	}
}

func (r *Receiver) fullScoreAt(start int, length Length) (float64, int, bool) {
	if start < 0 || start%coarseHop != 0 {
		return 0, 0, false
	}
	slot := r.frameSlot(start, length)
	if !slot.ready || slot.start != start {
		return 0, 0, false
	}
	return slot.score, slot.cfo, true
}

func (r *Receiver) considerIdlePeak(start int, length Length, minScore float64) {
	sc, ci, ok := r.fullScoreAt(start, length)
	if !ok || sc < minScore {
		return
	}
	for dt := coarseHop; dt <= arrivingLookahead; dt += coarseHop {
		left, _, lok := r.fullScoreAt(start-dt, length)
		if lok && sc+1e-9 < left {
			return
		}
		right, _, rok := r.fullScoreAt(start+dt, length)
		if rok && sc+1e-9 < right {
			return
		}
		if !rok && !r.flush && dt == coarseHop {
			return
		}
	}
	if r.alreadyFramed(length, start) {
		return
	}
	for _, h := range r.heard {
		if absInt(h.start-start) <= length.Samples()/2 {
			return
		}
	}
	d, ok := r.refineFull(start, r.bank.cfos[ci], length, 0, r.nfed)
	if !ok || d.Score < minScore {
		return
	}
	if r.alreadyFramed(d.Length, d.Start) {
		return
	}
	res, err := r.decodeAbs(d)
	if err != nil {
		return
	}
	if r.rejectIdleGhost(res) {
		return
	}
	r.emitFrame(res)
}

func (r *Receiver) refineFull(coarseStart int, coarseCFO float64, length Length, winLo, winHi int) (Detection, bool) {
	need := length.Samples()
	if coarseStart < 0 || coarseStart+need > r.nfed {
		return Detection{}, false
	}
	lo := coarseStart - refineTimeSpan
	hi := coarseStart + refineTimeSpan
	if winHi > 0 {
		if lo < winLo {
			lo = winLo
		}
		if hi > winHi {
			hi = winHi
		}
	}
	if lo < 0 {
		lo = 0
	}
	maxStart := r.nfed - need
	if hi > maxStart {
		hi = maxStart
	}
	if lo > hi {
		return Detection{}, false
	}
	lin0 := lo
	end := hi + need
	if end > r.nfed {
		end = r.nfed
	}
	buf := r.linearize(lin0, end-lin0)
	if buf == nil {
		return Detection{}, false
	}
	score0, _, _ := r.fullScoreAt(coarseStart, length)
	p := peak{start: coarseStart - lin0, score: score0}
	// A successful decode recomputes SNR from the payload tones, so skip
	// the sync-only estimate here.
	d := refinePeakWindowSNR(buf, p, coarseCFO, length, lo-lin0, hi-lin0, false)
	d.Start += lin0
	return d, true
}

func (r *Receiver) decodeAbs(d Detection) (Result, error) {
	need := d.Length.Samples()
	buf := r.linearize(d.Start, need)
	if buf == nil {
		return Result{}, errTimedWindow
	}
	local := d
	local.Start = 0
	res, err := DecodeAt(buf, local)
	if err != nil {
		return Result{}, err
	}
	res.Start = d.Start
	return res, nil
}

func (r *Receiver) maybeCandidates() {
	for _, c := range r.cands {
		if c.closed {
			continue
		}
		if c.tryLong && !c.middleDone && r.nfed >= c.start+longMiddleReadySamples() {
			r.checkpointLong(c)
		}
		wait := refineTimeSpan + coarseHop
		if !c.closed && c.tryShort && !c.shortTried && (r.flush || r.nfed >= c.start+ShortSamples+wait) && r.nfed >= c.start+ShortSamples {
			c.shortTried = true
			if r.tryCandidateLength(c, LengthShort) {
				continue
			}
		}
		if !c.closed && c.tryLong && !c.longTried && (r.flush || r.nfed >= c.start+LongSamples+wait) && r.nfed >= c.start+LongSamples {
			c.longTried = true
			if r.tryCandidateLength(c, LengthLong) {
				continue
			}
		}
		if !c.closed {
			r.finishCandidate(c, false)
		}
	}
	r.compactCands()
}

func (r *Receiver) checkpointLong(c *candidate) {
	c.middleDone = true
	bestStart, bestCFO, bestScore := r.recenterStartMiddle(c.start, c.freq)
	if bestScore < detectMinScoreLong {
		c.cancelled = true
		c.closed = true
		r.emitCancel(c)
		return
	}
	c.start = bestStart
	c.freq = bestCFO
	c.score = bestScore
	if c.laterEnd < c.start+LongSamples {
		c.laterEnd = c.start + LongSamples
	}
}

func (r *Receiver) recenterStartMiddle(around int, freq float64) (int, float64, float64) {
	lo := around - middleRecenterTime
	hi := around + middleRecenterTime
	if lo < 0 {
		lo = 0
	}
	need := longMiddleReadySamples()
	if hi+need > r.nfed {
		hi = r.nfed - need
	}
	bestScore := -1.0
	bestStart := around
	bestCFO := freq
	cfoLo := freq - middleRecenterCFO
	cfoHi := freq + middleRecenterCFO
	// Coarse grid first.
	grid0 := (lo / coarseHop) * coarseHop
	for start := grid0; start <= hi; start += coarseHop {
		if start < lo {
			continue
		}
		for ci, cfo := range r.bank.cfos {
			if cfo < cfoLo-1e-9 || cfo > cfoHi+1e-9 {
				continue
			}
			sc := r.specGroupsScore(start, ci, syncGroups(LengthLong)[:2])
			if sc > bestScore {
				bestScore = sc
				bestStart = start
				bestCFO = cfo
			}
		}
	}
	lin0 := lo - refineTimeSpan
	if lin0 < 0 {
		lin0 = 0
	}
	end := hi + refineTimeSpan + need
	if end > r.nfed {
		end = r.nfed
	}
	buf := r.linearize(lin0, end-lin0)
	if buf == nil {
		return bestStart, bestCFO, bestScore
	}
	g := syncGroups(LengthLong)
	st, cfo, sc := refineGroups(buf, bestStart-lin0, bestCFO, bestScore, need, lo-lin0, hi-lin0, g[:2])
	return st + lin0, cfo, sc
}

func (r *Receiver) tryCandidateLength(c *candidate, length Length) bool {
	if r.alreadyFramed(length, c.start) {
		c.framed = true
		c.closed = true
		return true
	}
	coarse := (c.start / coarseHop) * coarseHop
	best := -1.0
	bestStart := coarse
	bestCFO := 0
	for ds := -coarseHop; ds <= coarseHop; ds += coarseHop {
		st := coarse + ds
		sc, ci, ok := r.fullScoreAt(st, length)
		if !ok {
			// Score exactly if the coarse slot is missing.
			sc, ci = r.bestFullScore(st, length)
		}
		if sc > best {
			best = sc
			bestStart = st
			bestCFO = ci
		}
	}
	d, ok := r.refineFull(bestStart, r.bank.cfos[bestCFO], length, 0, r.nfed)
	if !ok {
		d = Detection{Length: length, Start: c.start, FreqHz: c.freq, Score: best}
	}
	if d.Score < detectMinScore(length) {
		return false
	}
	res, err := r.decodeAbs(d)
	if err != nil {
		return false
	}
	if r.rejectIdleGhost(res) {
		return false
	}
	c.framed = true
	c.closed = true
	r.emitFrame(res)
	return true
}

func (r *Receiver) finishCandidate(c *candidate, force bool) {
	if c.closed {
		return
	}
	shortDone := !c.tryShort || c.shortTried
	longDone := !c.tryLong || c.longTried
	if !force && !(shortDone && longDone) {
		if r.nfed < c.laterEnd {
			return
		}
		if !shortDone || !longDone {
			return
		}
	}
	if force {
		if c.tryShort && !c.shortTried && r.nfed >= c.start+ShortSamples {
			c.shortTried = true
			if r.tryCandidateLength(c, LengthShort) {
				return
			}
		}
		if c.tryLong && !c.longTried && r.nfed >= c.start+LongSamples {
			c.longTried = true
			if r.tryCandidateLength(c, LengthLong) {
				return
			}
		}
	}
	if c.framed {
		c.closed = true
		return
	}
	c.cancelled = true
	c.closed = true
	if c.arriving {
		r.emitCancel(c)
	}
}

func (r *Receiver) closeCandidatesForFrame(start int) {
	for _, c := range r.cands {
		if c.closed {
			continue
		}
		if absInt(c.start-start) <= sameFrameSamples {
			c.framed = true
			c.closed = true
		}
	}
}

func (r *Receiver) emitCancel(c *candidate) {
	for _, h := range r.heard {
		if absInt(h.start-c.start) <= sameFrameSamples {
			return
		}
	}
	for _, h := range r.cancels {
		if absInt(h.start-c.start) <= sameFrameSamples {
			return
		}
	}
	r.cancels = append(r.cancels, heardFrame{length: c.length, start: c.start})
	r.events = append(r.events, Event{
		Kind:        EventCancelled,
		Length:      c.length,
		Start:       c.start,
		ExpectedEnd: c.start + c.length.Samples(),
		FreqHz:      c.freq,
		Score:       c.score,
	})
}

func (r *Receiver) emitFrame(res Result) {
	if r.alreadyFramed(res.Length, res.Start) {
		return
	}
	// Same physical frame: opposite length within 192 samples.
	for _, h := range r.heard {
		if absInt(h.start-res.Start) <= sameFrameSamples {
			return
		}
	}
	r.heard = append(r.heard, heardFrame{length: res.Length, start: res.Start, score: res.Score})
	r.closeCandidatesForFrame(res.Start)
	r.events = append(r.events, Event{
		Kind:        EventFrame,
		Length:      res.Length,
		Start:       res.Start,
		ExpectedEnd: res.Start + res.Length.Samples(),
		FreqHz:      res.FreqHz,
		Score:       res.Score,
		SNRDB:       res.SNRDB,
		SNRValid:    res.SNRValid,
		Result:      res,
	})
}

func (r *Receiver) alreadyFramed(length Length, start int) bool {
	for _, h := range r.heard {
		if h.length == length && absInt(h.start-start) <= sameFrameSamples {
			return true
		}
		if h.length != length && absInt(h.start-start) <= sameFrameSamples {
			return true
		}
	}
	return false
}

func (r *Receiver) maybeTimed() {
	if !r.timed.active {
		return
	}
	exp := r.timed.expectedStart
	lo := exp - timedSearchHalfWindow
	hi := exp + timedSearchHalfWindow
	if !r.timed.shortDone && r.nfed >= hi+ShortSamples {
		r.runTimed(LengthShort, lo, hi)
		r.timed.shortDone = true
	}
	if !r.timed.longDone && r.nfed >= hi+LongSamples {
		r.runTimed(LengthLong, lo, hi)
		r.timed.longDone = true
	}
	if r.timed.shortDone && r.timed.longDone {
		r.timed.active = false
	}
}

func (r *Receiver) flushTimed() {
	exp := r.timed.expectedStart
	lo := exp - timedSearchHalfWindow
	hi := exp + timedSearchHalfWindow
	if !r.timed.shortDone {
		r.runTimed(LengthShort, lo, hi)
		r.timed.shortDone = true
	}
	if !r.timed.longDone {
		r.runTimed(LengthLong, lo, hi)
		r.timed.longDone = true
	}
}

func (r *Receiver) runTimed(length Length, lo, hi int) {
	if lo < 0 {
		lo = 0
	}
	need := length.Samples()
	maxStart := r.nfed - need
	if hi > maxStart {
		hi = maxStart
	}
	if hi < lo {
		return
	}
	end := hi + need
	buf := r.linearize(lo, end-lo)
	if buf == nil {
		return
	}
	p, cfos, ok := bestPeakInWindow(buf, length, 0, hi-lo)
	if !ok {
		return
	}
	d := refinePeakWindow(buf, p, cfos[p.cfoIdx], length, 0, hi-lo)
	d.Start += lo
	res, err := r.decodeAbs(d)
	if err != nil {
		return
	}
	r.emitFrame(res)
}

func (r *Receiver) loadSamples(samples []float64) {
	for _, x := range samples {
		r.samples[r.nfed%len(r.samples)] = x
		r.nfed++
	}
}

// timedSearchOnly runs the streaming timed search for one length and reports
// whether that search itself produced a CRC-good frame. Idle detection is not used.
func (r *Receiver) timedSearchOnly(length Length) (Result, bool) {
	exp := r.timed.expectedStart
	lo := exp - timedSearchHalfWindow
	hi := exp + timedSearchHalfWindow
	r.events = r.events[:0]
	before := len(r.heard)
	r.runTimed(length, lo, hi)
	if len(r.heard) == before {
		return Result{}, false
	}
	for i := len(r.events) - 1; i >= 0; i-- {
		if r.events[i].Kind == EventFrame && r.events[i].Length == length {
			return r.events[i].Result, true
		}
	}
	return Result{}, false
}

func (r *Receiver) compactCands() {
	if len(r.cands) >= 8 {
		dst := r.cands[:0]
		for _, c := range r.cands {
			if !c.closed {
				dst = append(dst, c)
			}
		}
		r.cands = dst
	}
	r.trimHeard()
}

func (r *Receiver) trimHeard() {
	cut := r.nfed - rxRetainSamples
	trim := func(in []heardFrame) []heardFrame {
		dst := in[:0]
		for _, h := range in {
			if h.start >= cut {
				dst = append(dst, h)
			}
		}
		return dst
	}
	r.heard = trim(r.heard)
	r.arriving = trim(r.arriving)
	r.cancels = trim(r.cancels)
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
