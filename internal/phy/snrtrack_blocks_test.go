package phy

import (
	"math"
	"math/rand"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

func snrTrackTestPayload() []byte { return []byte("snr-track-block") }

func snrTrackTestHeader() DataHeader {
	return DataHeader{Type: proto.FrameDATA, Session: 3, Seq: 2}
}

func snrTrackMeanPower(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	var p float64
	for _, v := range x {
		p += v * v
	}
	return p / float64(len(x))
}

func snrTrackTrueNoise(sigPower, snrDB float64, bw int) SNRTrackNoise {
	snr := math.Pow(10, snrDB/10)
	pNoise2500 := sigPower / snr
	return SNRTrackNoise{Density: pNoise2500 / snrTrackRefHz, BWHz: bw, Valid: true}
}

func snrTrackAddAWGN(samples []float64, snrDB float64, rng *rand.Rand) (noisy []float64, sigPower float64) {
	sigPower = snrTrackMeanPower(samples)
	if sigPower < 1e-18 {
		sigPower = 1e-18
	}
	out := make([]float64, len(samples))
	copy(out, samples)
	mfskAddNoiseFromPower(out, sigPower, snrDB, rng)
	return out, sigPower
}

func snrTrackClone(x []float64) []float64 {
	out := make([]float64, len(x))
	copy(out, x)
	return out
}

func snrTrackFrameMeanSNR(fr SNRTrackFrame) (float64, int) {
	var lin float64
	n := 0
	for _, b := range fr.Blocks {
		if !b.Valid {
			continue
		}
		lin += math.Pow(10, b.SNRDB/10)
		n++
	}
	if n == 0 {
		return 0, 0
	}
	return 10 * math.Log10(lin/float64(n)), n
}

func snrTrackDecodedFromEncode(gear int, payload []byte) *DecodeResult {
	info := PackInfo(gear, snrTrackTestHeader(), payload)
	return &DecodeResult{OK: true, Info: info, Gear: gear, RV: 0, Air: payload}
}

func TestSNRTrackOFDMAWGNTrackedAndInternal(t *testing.T) {
	payload := snrTrackTestPayload()
	snrs := []float64{-5, 5, 15}
	for _, gear := range []int{2, 3, 5, 6, 7, 8, 9, 10} {
		clean := EncodeDataFrame(gear, snrTrackTestHeader(), payload)
		nFrames := 6
		if proto.Gears[gear].BWHz == 500 {
			nFrames = 10
		}
		bw := proto.Gears[gear].BWHz
		for _, snr := range snrs {
			var errTracked, errInternal, errDD []float64
			for i := 0; i < nFrames; i++ {
				rng := rand.New(rand.NewSource(int64(1000*gear + 100*int(snr+20) + i)))
				noisy, pwr := snrTrackAddAWGN(clean, snr, rng)
				noise := snrTrackTrueNoise(pwr, snr, bw)
				pilot := MeasureBlockSNROFDM(noisy, 0, gear, 0, noise, nil)
				mean, n := snrTrackFrameMeanSNR(pilot)
				if n == 0 {
					t.Fatalf("gear %d snr %.0f tracked: no valid blocks", gear, snr)
				}
				errTracked = append(errTracked, mean-snr)

				internal := MeasureBlockSNROFDM(noisy, 0, gear, 0, SNRTrackNoise{}, nil)
				imean, in := snrTrackFrameMeanSNR(internal)
				if in == 0 {
					t.Fatalf("gear %d snr %.0f internal: no valid blocks", gear, snr)
				}
				errInternal = append(errInternal, imean-snr)

				dec := snrTrackDecodedFromEncode(gear, payload)
				dd := MeasureBlockSNROFDM(noisy, 0, gear, 0, noise, dec)
				dmean, dn := snrTrackFrameMeanSNR(dd)
				if dn == 0 {
					t.Fatalf("gear %d snr %.0f dd: no valid blocks", gear, snr)
				}
				if !dd.Blocks[0].DecisionDirected {
					t.Fatalf("gear %d snr %.0f: expected decision-directed", gear, snr)
				}
				errDD = append(errDD, dmean-snr)
			}
			if snr >= 5 {
				if e := snrTrackMean(errTracked); math.Abs(e) > 0.5 {
					t.Errorf("gear %d snr %.0f tracked mean signed error %.2f dB", gear, snr, e)
				}
				if e := snrTrackMean(errDD); math.Abs(e) > 0.5 {
					t.Errorf("gear %d snr %.0f dd tracked mean signed error %.2f dB", gear, snr, e)
				}
				if e := snrTrackMean(errInternal); math.Abs(e) > 1.5 {
					t.Errorf("gear %d snr %.0f internal mean signed error %.2f dB", gear, snr, e)
				}
			}
		}
	}
}

func TestSNRTrackOFDMCFO(t *testing.T) {
	payload := snrTrackTestPayload()
	for _, gear := range []int{2, 6, 10} {
		clean := EncodeDataFrame(gear, snrTrackTestHeader(), payload)
		for _, cfo := range []float64{50, -50} {
			shifted := channel.Apply(clean, channel.Config{CFOHz: cfo, NoAWGN: true, Seed: 3})
			rng := rand.New(rand.NewSource(int64(40 + gear + int(cfo))))
			noisy, pwr := snrTrackAddAWGN(shifted, 10, rng)
			noise := snrTrackTrueNoise(pwr, 10, proto.Gears[gear].BWHz)
			fr := MeasureBlockSNROFDM(noisy, 0, gear, cfo, noise, snrTrackDecodedFromEncode(gear, payload))
			mean, n := snrTrackFrameMeanSNR(fr)
			if n == 0 {
				t.Fatalf("gear %d cfo %.0f: no valid blocks", gear, cfo)
			}
			if math.Abs(mean-10) > 1.0 {
				t.Errorf("gear %d cfo %.0f: mean SNR %.2f, want ~10", gear, cfo, mean)
			}
		}
	}
}

func TestSNRTrackOFDMHalfFade(t *testing.T) {
	gear := 5
	clean := EncodeDataFrame(gear, snrTrackTestHeader(), snrTrackTestPayload())
	half := proto.ChirpSamples + (len(clean)-proto.ChirpSamples)/2
	faded := snrTrackClone(clean)
	scale := math.Pow(10, -10.0/20)
	for i := half; i < len(faded); i++ {
		faded[i] *= scale
	}
	rng := rand.New(rand.NewSource(9))
	noisy, pwr := snrTrackAddAWGN(clean, 15, rng)
	// Re-apply fade on the noisy copy of the faded clean frame.
	fadedNoisy := snrTrackClone(faded)
	mfskAddNoiseFromPower(fadedNoisy, pwr, 15, rand.New(rand.NewSource(9)))
	noise := snrTrackTrueNoise(pwr, 15, 2300)
	fr := MeasureBlockSNROFDM(fadedNoisy, 0, gear, 0, noise, nil)
	if len(fr.Blocks) < 2 {
		t.Fatalf("need at least two blocks, got %d", len(fr.Blocks))
	}
	first, _ := snrTrackFrameMeanSNR(SNRTrackFrame{Blocks: fr.Blocks[:1]})
	last, _ := snrTrackFrameMeanSNR(SNRTrackFrame{Blocks: fr.Blocks[len(fr.Blocks)-1:]})
	if !(last < first-3) {
		t.Fatalf("later blocks should read lower: first %.2f last %.2f", first, last)
	}
	_ = noisy
}

func TestSNRTrackOFDMFailedDecodeUsesPilots(t *testing.T) {
	gear := 6
	clean := EncodeDataFrame(gear, snrTrackTestHeader(), snrTrackTestPayload())
	rng := rand.New(rand.NewSource(11))
	noisy, pwr := snrTrackAddAWGN(clean, 8, rng)
	noise := snrTrackTrueNoise(pwr, 8, 2300)
	fr := MeasureBlockSNROFDM(noisy, 0, gear, 0, noise, &DecodeResult{OK: false, Gear: gear})
	if !fr.Failed {
		t.Fatal("expected Failed when decode result failed")
	}
	mean, n := snrTrackFrameMeanSNR(fr)
	if n == 0 {
		t.Fatal("failed decode should still return pilot readings")
	}
	if math.Abs(mean-8) > 1.0 {
		t.Fatalf("pilot SNR %.2f, want ~8", mean)
	}
	nilDec := MeasureBlockSNROFDM(noisy, 0, gear, 0, noise, nil)
	if nilDec.Failed {
		t.Fatal("nil decode must leave Failed false")
	}
}

func TestSNRTrackOFDMShortHighestGearAndRemainder(t *testing.T) {
	payload := snrTrackTestPayload()
	clean8 := EncodeDataFrame(10, snrTrackTestHeader(), payload)
	rng := rand.New(rand.NewSource(12))
	noisy, pwr := snrTrackAddAWGN(clean8, 12, rng)
	fr := MeasureBlockSNROFDM(noisy, 0, 10, 0, snrTrackTrueNoise(pwr, 12, 2300), nil)
	if len(fr.Blocks) != 1 || !fr.Blocks[0].Valid {
		t.Fatalf("short gear 8 should be one valid block, got %+v", fr.Blocks)
	}

	clean1 := EncodeDataFrame(2, snrTrackTestHeader(), payload)
	nSym1 := proto.TrainSymbols + proto.DataOFDMSymbols(2)
	if nSym1%snrTrackOFDMBlock != snrTrackOFDMHalf {
		t.Fatalf("gear 1 symbols %d should leave a remainder of %d", nSym1, snrTrackOFDMHalf)
	}
	noisy1, pwr1 := snrTrackAddAWGN(clean1, 12, rand.New(rand.NewSource(13)))
	fr1 := MeasureBlockSNROFDM(noisy1, 0, 2, 0, snrTrackTrueNoise(pwr1, 12, 500), nil)
	want1 := nSym1 / snrTrackOFDMBlock
	if nSym1%snrTrackOFDMBlock >= snrTrackOFDMHalf {
		want1++
	}
	if len(fr1.Blocks) != want1 {
		t.Fatalf("gear 1 blocks %d, want %d", len(fr1.Blocks), want1)
	}
	last1 := fr1.Blocks[len(fr1.Blocks)-1]
	if last1.Samples < snrTrackOFDMHalf*proto.SymbolLen {
		t.Fatalf("gear 1 remainder block too short: %+v", last1)
	}

	// Gear 3 leaves 4 symbols, shorter than half a block, so they merge.
	nSym3 := proto.TrainSymbols + proto.DataOFDMSymbols(5)
	if rem := nSym3 % snrTrackOFDMBlock; rem == 0 || rem >= snrTrackOFDMHalf {
		t.Fatalf("gear 3 symbols %d should leave a merged remainder, rem %d", nSym3, rem)
	}
	clean3 := EncodeDataFrame(5, snrTrackTestHeader(), payload)
	noisy3, pwr3 := snrTrackAddAWGN(clean3, 12, rand.New(rand.NewSource(14)))
	fr3 := MeasureBlockSNROFDM(noisy3, 0, 5, 0, snrTrackTrueNoise(pwr3, 12, 2300), nil)
	want3 := nSym3 / snrTrackOFDMBlock
	if len(fr3.Blocks) != want3 {
		t.Fatalf("gear 3 blocks %d, want %d after remainder merge", len(fr3.Blocks), want3)
	}
	last3 := fr3.Blocks[len(fr3.Blocks)-1]
	mergedSyms := snrTrackOFDMBlock + nSym3%snrTrackOFDMBlock
	if last3.Samples < mergedSyms*proto.SymbolLen {
		t.Fatalf("gear 3 merged block samples %d, want at least %d", last3.Samples, mergedSyms*proto.SymbolLen)
	}
}

func TestSNRTrackOFDMBandlimitedFallback(t *testing.T) {
	payload := snrTrackTestPayload()
	for _, gear := range []int{2, 3, 5, 6} {
		clean := EncodeDataFrame(gear, snrTrackTestHeader(), payload)
		nFrames := 8
		if proto.Gears[gear].BWHz == 500 {
			nFrames = 12
		}
		for _, snr := range []float64{5, 15} {
			var errs []float64
			for i := 0; i < nFrames; i++ {
				rng := rand.New(rand.NewSource(int64(6100 + gear*30 + int(snr)*3 + i)))
				noisy, _ := snrTrackAddAWGN(clean, snr, rng)
				filtered := dsp.RXBandpass(noisy)
				fr := MeasureBlockSNROFDM(filtered, 0, gear, 0, SNRTrackNoise{}, nil)
				mean, n := snrTrackFrameMeanSNR(fr)
				if n == 0 {
					t.Fatalf("gear %d snr %.0f bandlimited fallback: no valid blocks", gear, snr)
				}
				errs = append(errs, mean-snr)
			}
			if e := snrTrackMean(errs); math.Abs(e) > 1.5 {
				t.Errorf("gear %d snr %.0f bandlimited fallback mean signed error %.2f dB", gear, snr, e)
			}
		}
	}
}

func TestSNRTrackOFDMEdgeCases(t *testing.T) {
	gear := 5
	clean := EncodeDataFrame(gear, snrTrackTestHeader(), snrTrackTestPayload())
	orig := snrTrackClone(clean)

	noiseOnly := make([]float64, len(clean))
	rng := rand.New(rand.NewSource(21))
	for i := range noiseOnly {
		noiseOnly[i] = rng.NormFloat64() * 0.05
	}
	fr := MeasureBlockSNROFDM(noiseOnly, 0, gear, 0, SNRTrackNoise{Density: 0.05 * 0.05 / 6000, BWHz: 2300, Valid: true}, nil)
	if _, n := snrTrackFrameMeanSNR(fr); n == 0 {
		t.Fatal("noise-only with tracked density should still return valid deep/low blocks")
	}

	deep := snrTrackClone(clean)
	for i := range deep {
		deep[i] *= 1e-4
	}
	rng = rand.New(rand.NewSource(22))
	noisyDeep, pwr := snrTrackAddAWGN(clean, 10, rng)
	for i := proto.ChirpSamples; i < len(noisyDeep); i++ {
		noisyDeep[i] = rng.NormFloat64() * math.Sqrt(pwr*6000/2500/math.Pow(10, 1))
	}
	_ = deep
	fr = MeasureBlockSNROFDM(noisyDeep, 0, gear, 0, snrTrackTrueNoise(pwr, 10, 2300), nil)
	for _, b := range fr.Blocks {
		if b.Valid && b.SignalPower == 0 && b.SNRDB != -30 {
			t.Fatalf("deep fade floor: %+v", b)
		}
	}

	silent := make([]float64, len(clean))
	fr = MeasureBlockSNROFDM(silent, 0, gear, 0, SNRTrackNoise{}, nil)
	if len(fr.Blocks) != 1 || fr.Blocks[0].Valid {
		t.Fatalf("digital silence should be invalid, got %+v", fr.Blocks)
	}

	trunc := clean[:proto.ChirpSamples+100]
	fr = MeasureBlockSNROFDM(trunc, 0, gear, 0, SNRTrackNoise{}, nil)
	if len(fr.Blocks) != 1 || fr.Blocks[0].Valid {
		t.Fatalf("truncated input should be invalid, got %+v", fr.Blocks)
	}

	fr = MeasureBlockSNROFDM(clean, 0, 0, 0, SNRTrackNoise{}, nil)
	if len(fr.Blocks) != 1 || fr.Blocks[0].Valid {
		t.Fatal("bad gear should be invalid")
	}

	rng = rand.New(rand.NewSource(23))
	noisy, pwr := snrTrackAddAWGN(clean, 10, rng)
	fr = MeasureBlockSNROFDM(noisy, 0, gear, 0, snrTrackTrueNoise(pwr, 10, 500), nil)
	if _, n := snrTrackFrameMeanSNR(fr); n == 0 {
		t.Fatal("mismatched noise bandwidth should fall back to internal noise")
	}

	nan := snrTrackClone(clean)
	nan[proto.ChirpSamples+10] = math.NaN()
	fr = MeasureBlockSNROFDM(nan, 0, gear, 0, SNRTrackNoise{}, nil)
	if len(fr.Blocks) != 1 || fr.Blocks[0].Valid {
		t.Fatal("NaN input should be invalid")
	}

	MeasureBlockSNROFDM(clean, 0, gear, 0, SNRTrackNoise{}, nil)
	for i := range clean {
		if clean[i] != orig[i] {
			t.Fatal("MeasureBlockSNROFDM modified caller samples")
		}
	}
}

func TestSNRTrackSummaryDefinitions(t *testing.T) {
	if _, _, ok := SummarizeBlockSNR(nil); ok {
		t.Fatal("empty summary should be invalid")
	}
	one := []SNRTrackFrame{{Blocks: []SNRTrackBlock{{SNRDB: 7, Valid: true}}}}
	mean, p20, ok := SummarizeBlockSNR(one)
	if !ok || math.Abs(mean-7) > 1e-9 || math.Abs(p20-7) > 1e-9 {
		t.Fatalf("n=1: mean %.2f p20 %.2f ok %v", mean, p20, ok)
	}

	blocks := []SNRTrackBlock{
		{SNRDB: 0, Valid: true},
		{SNRDB: 10, Valid: true},
	}
	mean, p20, ok = SummarizeBlockSNR([]SNRTrackFrame{{Blocks: blocks}})
	if !ok {
		t.Fatal("n=2 invalid")
	}
	wantMean := 10 * math.Log10((1.0+10.0)/2)
	if math.Abs(mean-wantMean) > 1e-9 {
		t.Fatalf("linear mean %.4f want %.4f", mean, wantMean)
	}
	wantP20 := 0*0.8 + 10*0.2
	if math.Abs(p20-wantP20) > 1e-9 {
		t.Fatalf("n=2 p20 %.4f want %.4f", p20, wantP20)
	}

	three := []SNRTrackBlock{
		{SNRDB: -10, Valid: true},
		{SNRDB: 4, Valid: true},
		{SNRDB: 8, Valid: true},
	}
	_, p20, ok = SummarizeBlockSNR([]SNRTrackFrame{{Blocks: three}})
	if !ok || p20 < 4-1e-9 {
		t.Fatalf("n=3 p20 %.2f should clamp to second-lowest 4", p20)
	}

	eight := make([]SNRTrackBlock, 8)
	for i := 0; i < 8; i++ {
		eight[i] = SNRTrackBlock{SNRDB: float64(i), Valid: true}
	}
	_, p20, ok = SummarizeBlockSNR([]SNRTrackFrame{{Blocks: eight}})
	if !ok {
		t.Fatal("n=8 invalid")
	}
	// 0.20*(8-1)=1.4 → interpolate between 1 and 2
	want := 1*0.6 + 2*0.4
	if math.Abs(p20-want) > 1e-9 {
		t.Fatalf("n=8 p20 %.4f want %.4f", p20, want)
	}

	invalidMix := []SNRTrackFrame{{Blocks: []SNRTrackBlock{
		{SNRDB: 3, Valid: true},
		{SNRDB: 99, Valid: false},
		{SNRDB: 5, Valid: true},
	}}}
	mean, _, ok = SummarizeBlockSNR(invalidMix)
	if !ok {
		t.Fatal("mix invalid")
	}
	wantMean = 10 * math.Log10((math.Pow(10, 3.0/10)+math.Pow(10, 5.0/10))/2)
	if math.Abs(mean-wantMean) > 1e-9 {
		t.Fatalf("valid-only mean %.4f want %.4f", mean, wantMean)
	}
}

func snrTrackMean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	var s float64
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}
