package phy

const (
	fskCtrlRxRetainSeconds = 12
	fskCtrlRxRetainSamples = fskCtrlRxRetainSeconds * fskCtrlSampleRate
	fskCtrlRxSpecWindows   = fskCtrlRxRetainSamples / fskCtrlCoarseHop
)

// EventKind classifies a streaming receiver notification.
type FSKCtrlEventKind int

const (
	FSKCtrlEventArriving  FSKCtrlEventKind = iota // start sync group seen; a frame may be coming
	FSKCtrlEventCancelled                         // an arriving candidate did not hold up
	FSKCtrlEventFrame                             // a CRC-good frame decoded
)

func (k FSKCtrlEventKind) String() string {
	switch k {
	case FSKCtrlEventArriving:
		return "arriving"
	case FSKCtrlEventCancelled:
		return "cancelled"
	case FSKCtrlEventFrame:
		return "frame"
	default:
		return "unknown"
	}
}

// Event is one streaming-receiver notification. Sample indices are absolute
// counts of samples fed since NewReceiver, starting at 0.
type FSKCtrlEvent struct {
	Kind        FSKCtrlEventKind
	Length      FSKCtrlLength
	Start       int
	ExpectedEnd int
	FreqHz      float64
	Score       float64
	SNRDB       float64
	SNRValid    bool
	Result      FSKCtrlResult
	// Duplicate is set when this CRC-good frame shares a start with an
	// earlier opposite-length decode. The engine ignores a duplicate only
	// after the earlier frame passed session and callsign checks.
	Duplicate bool
}

type fskCtrlSpecRow struct {
	start int
	e     [][fskCtrlNTones]float32
}

type fskCtrlStartRec struct {
	start      int
	shortScore float64
	shortCFO   int
	longScore  float64
	longCFO    int
	ready      bool
	decided    bool
}

type fskCtrlFrameScoreRec struct {
	start   int
	score   float64
	cfo     int
	ready   bool
	decided bool
}

type fskCtrlCandidate struct {
	start      int
	freq       float64
	length     FSKCtrlLength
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

type fskCtrlHeardFrame struct {
	length FSKCtrlLength
	start  int
	score  float64
}

type fskCtrlTimedArm struct {
	active        bool
	expectedStart int
	shortDone     bool
	longDone      bool
}

// Receiver is a streaming slow-FSK control decoder.
type FSKCtrlReceiver struct {
	nfed    int
	samples []float64
	spec    []fskCtrlSpecRow
	bank    *fskCtrlSpecBank
	winBuf  []float64
	scratch []float64

	starts []fskCtrlStartRec
	shortF []fskCtrlFrameScoreRec
	longF  []fskCtrlFrameScoreRec

	nextStartScore int
	nextStartPeak  int
	nextShortScore int
	nextShortPeak  int
	nextLongScore  int
	nextLongPeak   int

	cands    []*fskCtrlCandidate
	heard    []fskCtrlHeardFrame
	arriving []fskCtrlHeardFrame
	cancels  []fskCtrlHeardFrame

	timed fskCtrlTimedArm
	flush bool

	events []FSKCtrlEvent
}

// NewReceiver allocates a streaming receiver with bounded ring buffers.
func NewFSKCtrlReceiver() *FSKCtrlReceiver {
	r := &FSKCtrlReceiver{
		samples: make([]float64, fskCtrlRxRetainSamples),
		spec:    make([]fskCtrlSpecRow, fskCtrlRxSpecWindows),
		bank:    fskCtrlNewSpecBank(),
		winBuf:  make([]float64, fskCtrlSymSamp),
		starts:  make([]fskCtrlStartRec, fskCtrlRxSpecWindows),
		shortF:  make([]fskCtrlFrameScoreRec, fskCtrlRxSpecWindows),
		longF:   make([]fskCtrlFrameScoreRec, fskCtrlRxSpecWindows),
	}
	nCFO := r.bank.nCFO
	for i := range r.spec {
		r.spec[i].start = -1
		r.spec[i].e = make([][fskCtrlNTones]float32, nCFO)
	}
	return r
}

func (r *FSKCtrlReceiver) sampleCap() int { return len(r.samples) }
func (r *FSKCtrlReceiver) specCap() int   { return len(r.spec) }

// Feed appends the next audio chunk and returns events that became known.
func (r *FSKCtrlReceiver) Feed(chunk []float64) []FSKCtrlEvent {
	r.events = r.events[:0]
	r.flush = false
	for _, x := range chunk {
		r.push(x)
	}
	r.trimHeard()
	return r.takeEvents()
}

// DecideBuffered finishes idle-search peaks whose full frame is already in
// the buffer. Unlike Flush, it does not cancel open candidates or run the
// timed-reply search, so a streaming engine can call it after every chunk.
func (r *FSKCtrlReceiver) DecideBuffered() []FSKCtrlEvent {
	r.events = r.events[:0]
	r.flush = true
	r.maybeStartNotices()
	r.maybeIdleSearch()
	r.maybeCandidates()
	r.flush = false
	r.trimHeard()
	return r.takeEvents()
}

// Flush ends the stream, finishing fully received candidates and cancelling the rest.
func (r *FSKCtrlReceiver) Flush() []FSKCtrlEvent {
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
func (r *FSKCtrlReceiver) ArmTimedReply(expectedStart int) {
	r.timed = fskCtrlTimedArm{active: true, expectedStart: expectedStart}
}

// DisarmTimedReply leaves timed-reply mode.
func (r *FSKCtrlReceiver) DisarmTimedReply() {
	r.timed = fskCtrlTimedArm{}
}

func (r *FSKCtrlReceiver) takeEvents() []FSKCtrlEvent {
	if len(r.events) == 0 {
		return nil
	}
	out := make([]FSKCtrlEvent, len(r.events))
	copy(out, r.events)
	return out
}

func (r *FSKCtrlReceiver) push(x float64) {
	r.samples[r.nfed%len(r.samples)] = x
	r.nfed++
	if r.nfed >= fskCtrlSymSamp && (r.nfed-fskCtrlSymSamp)%fskCtrlCoarseHop == 0 {
		r.computeWindow(r.nfed - fskCtrlSymSamp)
		r.maybeStartNotices()
		r.maybeIdleSearch()
	}
	r.maybeCandidates()
	r.maybeTimed()
}

func (r *FSKCtrlReceiver) computeWindow(start int) {
	if !r.copyAbs(start, fskCtrlSymSamp, r.winBuf) {
		return
	}
	row := &r.spec[(start/fskCtrlCoarseHop)%len(r.spec)]
	row.start = start
	r.bank.windowNorm(r.winBuf, row.e)
}

func (r *FSKCtrlReceiver) copyAbs(start, n int, dst []float64) bool {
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

func (r *FSKCtrlReceiver) linearize(start, n int) []float64 {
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

func (r *FSKCtrlReceiver) specEnergy(winStart, cfoIdx, tone int) (float64, bool) {
	if winStart < 0 || winStart%fskCtrlCoarseHop != 0 || cfoIdx < 0 || cfoIdx >= r.bank.nCFO {
		return 0, false
	}
	row := r.spec[(winStart/fskCtrlCoarseHop)%len(r.spec)]
	if row.start != winStart {
		return 0, false
	}
	return float64(row.e[cfoIdx][tone]), true
}

func (r *FSKCtrlReceiver) specGroupsScore(start, cfoIdx int, groups []fskCtrlSyncGroup) float64 {
	var sum float64
	n := 0
	for _, g := range groups {
		for i, tone := range g.tones {
			e, ok := r.specEnergy(start+(g.pos+i)*fskCtrlSymSamp, cfoIdx, tone)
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

func (r *FSKCtrlReceiver) bestStartScore(start int, length FSKCtrlLength) (float64, int) {
	groups := []fskCtrlSyncGroup{fskCtrlSyncGroups(length)[0]}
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

func (r *FSKCtrlReceiver) bestFullScore(start int, length FSKCtrlLength) (float64, int) {
	groups := fskCtrlSyncGroups(length)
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

func (r *FSKCtrlReceiver) startSlot(start int) *fskCtrlStartRec {
	return &r.starts[(start/fskCtrlCoarseHop)%len(r.starts)]
}

func (r *FSKCtrlReceiver) frameSlot(start int, length FSKCtrlLength) *fskCtrlFrameScoreRec {
	if length == FSKCtrlLengthLong {
		return &r.longF[(start/fskCtrlCoarseHop)%len(r.longF)]
	}
	return &r.shortF[(start/fskCtrlCoarseHop)%len(r.shortF)]
}

func (r *FSKCtrlReceiver) maybeStartNotices() {
	scoreLimit := r.nfed - fskCtrlStartGroupSamples
	for start := r.nextStartScore; start <= scoreLimit; start += fskCtrlCoarseHop {
		if start+fskCtrlStartGroupSamples > r.nfed {
			break
		}
		ss, sci := r.bestStartScore(start, FSKCtrlLengthShort)
		ls, lci := r.bestStartScore(start, FSKCtrlLengthLong)
		*r.startSlot(start) = fskCtrlStartRec{start: start, shortScore: ss, shortCFO: sci, longScore: ls, longCFO: lci, ready: true}
		r.nextStartScore = start + fskCtrlCoarseHop
	}
	peakLimit := scoreLimit
	if !r.flush {
		peakLimit -= fskCtrlArrivingLookahead
	}
	for start := r.nextStartPeak; start <= peakLimit; start += fskCtrlCoarseHop {
		slot := r.startSlot(start)
		if !slot.ready || slot.start != start {
			break
		}
		if !slot.decided {
			slot.decided = true
			r.considerArriving(start)
		}
		r.nextStartPeak = start + fskCtrlCoarseHop
	}
}

func (r *FSKCtrlReceiver) startScoreAt(start int, length FSKCtrlLength) (float64, int, bool) {
	if start < 0 || start%fskCtrlCoarseHop != 0 {
		return 0, 0, false
	}
	slot := r.startSlot(start)
	if !slot.ready || slot.start != start {
		return 0, 0, false
	}
	if length == FSKCtrlLengthLong {
		return slot.longScore, slot.longCFO, true
	}
	return slot.shortScore, slot.shortCFO, true
}

func (r *FSKCtrlReceiver) considerArriving(start int) {
	shortPeak := r.isStartPeak(start, FSKCtrlLengthShort)
	longPeak := r.isStartPeak(start, FSKCtrlLengthLong)
	if !shortPeak && !longPeak {
		return
	}
	ss, sci, _ := r.startScoreAt(start, FSKCtrlLengthShort)
	ls, lci, _ := r.startScoreAt(start, FSKCtrlLengthLong)

	length := FSKCtrlLengthShort
	cfoIdx := sci
	tryShort, tryLong := shortPeak, longPeak
	if longPeak && (!shortPeak || ls/fskCtrlStartMinScoreLong > ss/fskCtrlStartMinScoreShort) {
		length = FSKCtrlLengthLong
		cfoIdx = lci
	}
	if shortPeak && longPeak {
		tryShort, tryLong = true, true
	}

	peakScore := ss
	if length == FSKCtrlLengthLong {
		peakScore = ls
	}
	// Merge with a nearby opposite-length peak already recorded.
	if r.nearArriving(start) || r.suppressArriving(start, length, peakScore) {
		return
	}

	refStart, refCFO, refScore := r.refineStartGroup(start, r.bank.cfos[cfoIdx], length)
	later := refStart + length.Samples()
	if tryShort && tryLong {
		if end := refStart + FSKCtrlLongSamples; end > later {
			later = end
		}
	}
	c := &fskCtrlCandidate{
		start:    refStart,
		freq:     refCFO,
		length:   length,
		score:    refScore,
		tryShort: tryShort || length == FSKCtrlLengthShort,
		tryLong:  tryLong || length == FSKCtrlLengthLong,
		laterEnd: later,
		arriving: true,
	}
	if tryShort && !tryLong {
		c.tryLong = false
		c.laterEnd = refStart + FSKCtrlShortSamples
	}
	if tryLong && !tryShort {
		c.tryShort = false
		c.laterEnd = refStart + FSKCtrlLongSamples
	}
	r.cands = append(r.cands, c)
	r.arriving = append(r.arriving, fskCtrlHeardFrame{length: length, start: refStart})
	r.events = append(r.events, FSKCtrlEvent{
		Kind:        FSKCtrlEventArriving,
		Length:      length,
		Start:       refStart,
		ExpectedEnd: refStart + length.Samples(),
		FreqHz:      refCFO,
		Score:       refScore,
	})
}

func (r *FSKCtrlReceiver) isStartPeak(start int, length FSKCtrlLength) bool {
	sc, _, ok := r.startScoreAt(start, length)
	if !ok || sc < fskCtrlStartMinScore(length) {
		return false
	}
	for dt := fskCtrlCoarseHop; dt <= fskCtrlArrivingLookahead; dt += fskCtrlCoarseHop {
		left, _, lok := r.startScoreAt(start-dt, length)
		if lok && sc+1e-9 < left {
			return false
		}
		right, _, rok := r.startScoreAt(start+dt, length)
		if rok && sc+1e-9 < right {
			return false
		}
		if !rok && !r.flush && dt == fskCtrlCoarseHop {
			return false
		}
	}
	return true
}

func (r *FSKCtrlReceiver) nearArriving(start int) bool {
	for _, h := range r.arriving {
		if fskCtrlAbsInt(h.start-start) <= fskCtrlStartGroupSamples {
			return true
		}
	}
	for _, c := range r.cands {
		if fskCtrlAbsInt(c.start-start) <= fskCtrlStartGroupSamples {
			return true
		}
	}
	return false
}

func (r *FSKCtrlReceiver) suppressArriving(start int, length FSKCtrlLength, score float64) bool {
	for _, h := range r.heard {
		end := h.start + h.length.Samples()
		if start >= h.start && start < end {
			return true
		}
	}
	ratio := score / fskCtrlStartMinScore(length)
	for _, c := range r.cands {
		if c.closed {
			continue
		}
		if fskCtrlAbsInt(c.start-start) <= fskCtrlSameFrameSamples {
			continue
		}
		if start >= c.start && start < c.laterEnd {
			candRatio := c.score / fskCtrlStartMinScore(c.length)
			if ratio < candRatio {
				return true
			}
		}
	}
	return false
}

func (r *FSKCtrlReceiver) refineStartGroup(coarseStart int, coarseCFO float64, length FSKCtrlLength) (int, float64, float64) {
	need := fskCtrlStartGroupSamples
	lo := coarseStart - fskCtrlRefineTimeSpan
	hi := coarseStart + fskCtrlRefineTimeSpan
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
	st, cfo, sc := fskCtrlRefineGroups(buf, coarseStart-lin0, coarseCFO, score0, need, lo-lin0, hi-lin0, []fskCtrlSyncGroup{fskCtrlSyncGroups(length)[0]})
	return st + lin0, cfo, sc
}

func (r *FSKCtrlReceiver) maybeIdleSearch() {
	r.searchLength(FSKCtrlLengthShort)
	r.searchLength(FSKCtrlLengthLong)
}

func (r *FSKCtrlReceiver) searchLength(length FSKCtrlLength) {
	need := length.Samples()
	nextScore := &r.nextShortScore
	nextPeak := &r.nextShortPeak
	if length == FSKCtrlLengthLong {
		nextScore = &r.nextLongScore
		nextPeak = &r.nextLongPeak
	}
	scoreLimit := r.nfed - need
	for start := *nextScore; start <= scoreLimit; start += fskCtrlCoarseHop {
		if start+need > r.nfed {
			break
		}
		sc, ci := r.bestFullScore(start, length)
		*r.frameSlot(start, length) = fskCtrlFrameScoreRec{start: start, score: sc, cfo: ci, ready: true}
		*nextScore = start + fskCtrlCoarseHop
	}
	peakLimit := scoreLimit
	if !r.flush {
		peakLimit -= fskCtrlArrivingLookahead
	}
	minScore := fskCtrlDetectMinScore(length)
	for start := *nextPeak; start <= peakLimit; start += fskCtrlCoarseHop {
		slot := r.frameSlot(start, length)
		if !slot.ready || slot.start != start {
			break
		}
		if !slot.decided {
			slot.decided = true
			r.considerIdlePeak(start, length, minScore)
		}
		*nextPeak = start + fskCtrlCoarseHop
	}
}

func (r *FSKCtrlReceiver) fullScoreAt(start int, length FSKCtrlLength) (float64, int, bool) {
	if start < 0 || start%fskCtrlCoarseHop != 0 {
		return 0, 0, false
	}
	slot := r.frameSlot(start, length)
	if !slot.ready || slot.start != start {
		return 0, 0, false
	}
	return slot.score, slot.cfo, true
}

func (r *FSKCtrlReceiver) considerIdlePeak(start int, length FSKCtrlLength, minScore float64) {
	sc, ci, ok := r.fullScoreAt(start, length)
	if !ok || sc < minScore {
		return
	}
	for dt := fskCtrlCoarseHop; dt <= fskCtrlArrivingLookahead; dt += fskCtrlCoarseHop {
		left, _, lok := r.fullScoreAt(start-dt, length)
		if lok && sc+1e-9 < left {
			return
		}
		right, _, rok := r.fullScoreAt(start+dt, length)
		if rok && sc+1e-9 < right {
			return
		}
		if !rok && !r.flush && dt == fskCtrlCoarseHop {
			return
		}
	}
	if r.alreadyFramed(length, start) {
		return
	}
	for _, h := range r.heard {
		if h.length == length && fskCtrlAbsInt(h.start-start) <= length.Samples()/2 {
			return
		}
		// Opposite length at the same start is the both-CRC case and is
		// reported separately. A nearby opposite-length frame that is not
		// the same start still suppresses this peak.
		if h.length != length && fskCtrlAbsInt(h.start-start) > fskCtrlSameFrameSamples && fskCtrlAbsInt(h.start-start) <= length.Samples()/2 {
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

func (r *FSKCtrlReceiver) refineFull(coarseStart int, coarseCFO float64, length FSKCtrlLength, winLo, winHi int) (FSKCtrlDetection, bool) {
	need := length.Samples()
	if coarseStart < 0 || coarseStart+need > r.nfed {
		return FSKCtrlDetection{}, false
	}
	lo := coarseStart - fskCtrlRefineTimeSpan
	hi := coarseStart + fskCtrlRefineTimeSpan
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
		return FSKCtrlDetection{}, false
	}
	lin0 := lo
	end := hi + need
	if end > r.nfed {
		end = r.nfed
	}
	buf := r.linearize(lin0, end-lin0)
	if buf == nil {
		return FSKCtrlDetection{}, false
	}
	score0, _, _ := r.fullScoreAt(coarseStart, length)
	p := fskCtrlPeak{start: coarseStart - lin0, score: score0}
	// A successful decode recomputes SNR from the payload tones, so skip
	// the sync-only estimate here.
	d := fskCtrlRefinePeakWindowSNR(buf, p, coarseCFO, length, lo-lin0, hi-lin0, false)
	d.Start += lin0
	return d, true
}

func (r *FSKCtrlReceiver) decodeAbs(d FSKCtrlDetection) (FSKCtrlResult, error) {
	need := d.Length.Samples()
	buf := r.linearize(d.Start, need)
	if buf == nil {
		return FSKCtrlResult{}, fskCtrlErrTimedWindow
	}
	local := d
	local.Start = 0
	res, err := DecodeAtFSKCtrl(buf, local)
	if err != nil {
		return FSKCtrlResult{}, err
	}
	res.Start = d.Start
	return res, nil
}

func (r *FSKCtrlReceiver) maybeCandidates() {
	for _, c := range r.cands {
		if c.closed {
			continue
		}
		if c.tryLong && !c.middleDone && r.nfed >= c.start+fskCtrlLongMiddleReadySamples() {
			r.checkpointLong(c)
		}
		wait := fskCtrlRefineTimeSpan + 2*fskCtrlCoarseHop
		if !c.closed && c.tryShort && !c.shortTried && (r.flush || r.nfed >= c.start+FSKCtrlShortSamples+wait) && r.nfed >= c.start+FSKCtrlShortSamples {
			c.shortTried = true
			if r.tryCandidateLength(c, FSKCtrlLengthShort) {
				continue
			}
		}
		if !c.closed && c.tryLong && !c.longTried && (r.flush || r.nfed >= c.start+FSKCtrlLongSamples+wait) && r.nfed >= c.start+FSKCtrlLongSamples {
			c.longTried = true
			if r.tryCandidateLength(c, FSKCtrlLengthLong) {
				continue
			}
		}
		if !c.closed {
			r.finishCandidate(c, false)
		}
	}
	r.compactCands()
}

func (r *FSKCtrlReceiver) checkpointLong(c *fskCtrlCandidate) {
	c.middleDone = true
	bestStart, bestCFO, bestScore := r.recenterStartMiddle(c.start, c.freq)
	if bestScore < fskCtrlDetectMinScoreLong {
		c.cancelled = true
		c.closed = true
		r.emitCancel(c)
		return
	}
	c.start = bestStart
	c.freq = bestCFO
	c.score = bestScore
	if c.laterEnd < c.start+FSKCtrlLongSamples {
		c.laterEnd = c.start + FSKCtrlLongSamples
	}
}

func (r *FSKCtrlReceiver) recenterStartMiddle(around int, freq float64) (int, float64, float64) {
	lo := around - fskCtrlMiddleRecenterTime
	hi := around + fskCtrlMiddleRecenterTime
	if lo < 0 {
		lo = 0
	}
	need := fskCtrlLongMiddleReadySamples()
	if hi+need > r.nfed {
		hi = r.nfed - need
	}
	bestScore := -1.0
	bestStart := around
	bestCFO := freq
	cfoLo := freq - fskCtrlMiddleRecenterCFO
	cfoHi := freq + fskCtrlMiddleRecenterCFO
	// Coarse grid first.
	grid0 := (lo / fskCtrlCoarseHop) * fskCtrlCoarseHop
	for start := grid0; start <= hi; start += fskCtrlCoarseHop {
		if start < lo {
			continue
		}
		for ci, cfo := range r.bank.cfos {
			if cfo < cfoLo-1e-9 || cfo > cfoHi+1e-9 {
				continue
			}
			sc := r.specGroupsScore(start, ci, fskCtrlSyncGroups(FSKCtrlLengthLong)[:2])
			if sc > bestScore {
				bestScore = sc
				bestStart = start
				bestCFO = cfo
			}
		}
	}
	lin0 := lo - fskCtrlRefineTimeSpan
	if lin0 < 0 {
		lin0 = 0
	}
	end := hi + fskCtrlRefineTimeSpan + need
	if end > r.nfed {
		end = r.nfed
	}
	buf := r.linearize(lin0, end-lin0)
	if buf == nil {
		return bestStart, bestCFO, bestScore
	}
	g := fskCtrlSyncGroups(FSKCtrlLengthLong)
	st, cfo, sc := fskCtrlRefineGroups(buf, bestStart-lin0, bestCFO, bestScore, need, lo-lin0, hi-lin0, g[:2])
	return st + lin0, cfo, sc
}

func (r *FSKCtrlReceiver) tryCandidateLength(c *fskCtrlCandidate, length FSKCtrlLength) bool {
	if r.alreadyFramed(length, c.start) {
		c.framed = true
		c.closed = true
		return true
	}
	coarse := (c.start / fskCtrlCoarseHop) * fskCtrlCoarseHop
	best := -1.0
	bestStart := coarse
	bestCFO := 0
	for ds := -fskCtrlCoarseHop; ds <= fskCtrlCoarseHop; ds += fskCtrlCoarseHop {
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
		d = FSKCtrlDetection{Length: length, Start: c.start, FreqHz: c.freq, Score: best}
	}
	if d.Score < fskCtrlDetectMinScore(length) {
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

func (r *FSKCtrlReceiver) finishCandidate(c *fskCtrlCandidate, force bool) {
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
		if c.tryShort && !c.shortTried && r.nfed >= c.start+FSKCtrlShortSamples {
			c.shortTried = true
			if r.tryCandidateLength(c, FSKCtrlLengthShort) {
				return
			}
		}
		if c.tryLong && !c.longTried && r.nfed >= c.start+FSKCtrlLongSamples {
			c.longTried = true
			if r.tryCandidateLength(c, FSKCtrlLengthLong) {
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

func (r *FSKCtrlReceiver) closeCandidatesForFrame(start int) {
	for _, c := range r.cands {
		if c.closed {
			continue
		}
		if fskCtrlAbsInt(c.start-start) <= fskCtrlSameFrameSamples {
			c.framed = true
			c.closed = true
		}
	}
}

func (r *FSKCtrlReceiver) emitCancel(c *fskCtrlCandidate) {
	for _, h := range r.heard {
		if fskCtrlAbsInt(h.start-c.start) <= fskCtrlSameFrameSamples {
			return
		}
	}
	for _, h := range r.cancels {
		if fskCtrlAbsInt(h.start-c.start) <= fskCtrlSameFrameSamples {
			return
		}
	}
	r.cancels = append(r.cancels, fskCtrlHeardFrame{length: c.length, start: c.start})
	r.events = append(r.events, FSKCtrlEvent{
		Kind:        FSKCtrlEventCancelled,
		Length:      c.length,
		Start:       c.start,
		ExpectedEnd: c.start + c.length.Samples(),
		FreqHz:      c.freq,
		Score:       c.score,
	})
}

func (r *FSKCtrlReceiver) emitFrame(res FSKCtrlResult) {
	if r.alreadyFramed(res.Length, res.Start) {
		return
	}
	dup := false
	if _, ok := r.oppositeHeard(res.Length, res.Start); ok {
		// Both lengths passed CRC at the same start. Never delay a short
		// frame to wait for a long decode. The later frame is reported as
		// a duplicate so a false earlier decode cannot hide a valid later
		// one; the engine applies session, callsign, and score-ratio checks.
		dup = true
	}
	r.heard = append(r.heard, fskCtrlHeardFrame{length: res.Length, start: res.Start, score: res.Score})
	r.closeCandidatesForFrame(res.Start)
	r.events = append(r.events, FSKCtrlEvent{
		Kind:        FSKCtrlEventFrame,
		Length:      res.Length,
		Start:       res.Start,
		ExpectedEnd: res.Start + res.Length.Samples(),
		FreqHz:      res.FreqHz,
		Score:       res.Score,
		SNRDB:       res.SNRDB,
		SNRValid:    res.SNRValid,
		Result:      res,
		Duplicate:   dup,
	})
}

func (r *FSKCtrlReceiver) alreadyFramed(length FSKCtrlLength, start int) bool {
	for _, h := range r.heard {
		if h.length == length && fskCtrlAbsInt(h.start-start) <= fskCtrlSameFrameSamples {
			return true
		}
	}
	return false
}

func fskCtrlScoreRatio(score float64, length FSKCtrlLength) float64 {
	th := fskCtrlDetectMinScore(length)
	if th <= 0 {
		return 0
	}
	return score / th
}

func (r *FSKCtrlReceiver) oppositeHeard(length FSKCtrlLength, start int) (fskCtrlHeardFrame, bool) {
	for _, h := range r.heard {
		if h.length != length && fskCtrlAbsInt(h.start-start) <= fskCtrlSameFrameSamples {
			return h, true
		}
	}
	return fskCtrlHeardFrame{}, false
}

func (r *FSKCtrlReceiver) maybeTimed() {
	if !r.timed.active {
		return
	}
	exp := r.timed.expectedStart
	lo := exp - fskCtrlTimedSearchHalfWindow
	hi := exp + fskCtrlTimedSearchHalfWindow
	if !r.timed.shortDone && r.nfed >= hi+FSKCtrlShortSamples {
		r.runTimed(FSKCtrlLengthShort, lo, hi)
		r.timed.shortDone = true
	}
	if !r.timed.longDone && r.nfed >= hi+FSKCtrlLongSamples {
		r.runTimed(FSKCtrlLengthLong, lo, hi)
		r.timed.longDone = true
	}
	if r.timed.shortDone && r.timed.longDone {
		r.timed.active = false
	}
}

func (r *FSKCtrlReceiver) flushTimed() {
	exp := r.timed.expectedStart
	lo := exp - fskCtrlTimedSearchHalfWindow
	hi := exp + fskCtrlTimedSearchHalfWindow
	if !r.timed.shortDone {
		r.runTimed(FSKCtrlLengthShort, lo, hi)
		r.timed.shortDone = true
	}
	if !r.timed.longDone {
		r.runTimed(FSKCtrlLengthLong, lo, hi)
		r.timed.longDone = true
	}
}

func (r *FSKCtrlReceiver) runTimed(length FSKCtrlLength, lo, hi int) {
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
	p, cfos, ok := fskCtrlBestPeakInWindow(buf, length, 0, hi-lo)
	if !ok {
		return
	}
	d := fskCtrlRefinePeakWindow(buf, p, cfos[p.cfoIdx], length, 0, hi-lo)
	d.Start += lo
	if d.Start < lo {
		d.Start = lo
	}
	if d.Start > hi {
		d.Start = hi
	}
	res, err := r.decodeAbs(d)
	if err != nil {
		return
	}
	r.emitFrame(res)
}

func (r *FSKCtrlReceiver) loadSamples(samples []float64) {
	for _, x := range samples {
		r.samples[r.nfed%len(r.samples)] = x
		r.nfed++
	}
}

// timedSearchOnly runs the streaming timed search for one length and reports
// whether that search itself produced a CRC-good frame. Idle detection is not used.
func (r *FSKCtrlReceiver) timedSearchOnly(length FSKCtrlLength) (FSKCtrlResult, bool) {
	exp := r.timed.expectedStart
	lo := exp - fskCtrlTimedSearchHalfWindow
	hi := exp + fskCtrlTimedSearchHalfWindow
	r.events = r.events[:0]
	before := len(r.heard)
	r.runTimed(length, lo, hi)
	if len(r.heard) == before {
		return FSKCtrlResult{}, false
	}
	for i := len(r.events) - 1; i >= 0; i-- {
		if r.events[i].Kind == FSKCtrlEventFrame && r.events[i].Length == length {
			return r.events[i].Result, true
		}
	}
	return FSKCtrlResult{}, false
}

func (r *FSKCtrlReceiver) compactCands() {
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

func (r *FSKCtrlReceiver) trimHeard() {
	cut := r.nfed - fskCtrlRxRetainSamples
	trim := func(in []fskCtrlHeardFrame) []fskCtrlHeardFrame {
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

func fskCtrlAbsInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
