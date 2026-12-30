package phy

import (
	"math"
	"math/rand"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestSNRTrackFSKDataAWGN(t *testing.T) {
	payload := snrTrackTestPayload()
	clean := EncodeDataFrame(0, snrTrackTestHeader(), payload)
	snrs := []float64{-5, 5, 15}
	for _, snr := range snrs {
		var errTracked, errInternal, errDD []float64
		for i := 0; i < 8; i++ {
			rng := rand.New(rand.NewSource(int64(3000 + 50*int(snr+20) + i)))
			noisy, pwr := snrTrackAddAWGN(clean, snr, rng)
			noise := snrTrackTrueNoise(pwr, snr, 500)
			fr := MeasureBlockSNRFSK(noisy, 0, 0, noise, nil)
			mean, n := snrTrackFrameMeanSNR(fr)
			if n == 0 {
				t.Fatalf("fsk snr %.0f tracked: no valid blocks", snr)
			}
			errTracked = append(errTracked, mean-snr)

			internal := MeasureBlockSNRFSK(noisy, 0, 0, SNRTrackNoise{}, nil)
			imean, in := snrTrackFrameMeanSNR(internal)
			if in == 0 {
				t.Fatalf("fsk snr %.0f internal: no valid blocks", snr)
			}
			errInternal = append(errInternal, imean-snr)

			dec := snrTrackDecodedFromEncode(0, payload)
			dd := MeasureBlockSNRFSK(noisy, 0, 0, noise, dec)
			dmean, dn := snrTrackFrameMeanSNR(dd)
			if dn == 0 || !dd.Blocks[0].DecisionDirected {
				t.Fatalf("fsk snr %.0f dd failed", snr)
			}
			errDD = append(errDD, dmean-snr)
		}
		if snr >= 5 {
			if e := snrTrackMean(errTracked); math.Abs(e) > 0.5 {
				t.Errorf("fsk snr %.0f tracked mean signed error %.2f dB", snr, e)
			}
			if e := snrTrackMean(errDD); math.Abs(e) > 0.5 {
				t.Errorf("fsk snr %.0f dd mean signed error %.2f dB", snr, e)
			}
			if e := snrTrackMean(errInternal); math.Abs(e) > 1.5 {
				t.Errorf("fsk snr %.0f internal mean signed error %.2f dB", snr, e)
			}
		}
	}
}

func TestSNRTrackFSKDataCFOAndFailed(t *testing.T) {
	clean := EncodeDataFrame(0, snrTrackTestHeader(), snrTrackTestPayload())
	for _, cfo := range []float64{50, -50} {
		shifted := channel.Apply(clean, channel.Config{CFOHz: cfo, NoAWGN: true, Seed: 4})
		rng := rand.New(rand.NewSource(int64(50 + int(cfo))))
		noisy, pwr := snrTrackAddAWGN(shifted, 10, rng)
		fr := MeasureBlockSNRFSK(noisy, 0, cfo, snrTrackTrueNoise(pwr, 10, 500), snrTrackDecodedFromEncode(0, snrTrackTestPayload()))
		mean, n := snrTrackFrameMeanSNR(fr)
		if n == 0 {
			t.Fatalf("fsk cfo %.0f: no valid blocks", cfo)
		}
		if math.Abs(mean-10) > 1.0 {
			t.Errorf("fsk cfo %.0f: mean %.2f", cfo, mean)
		}
	}
	rng := rand.New(rand.NewSource(15))
	noisy, pwr := snrTrackAddAWGN(clean, 6, rng)
	fr := MeasureBlockSNRFSK(noisy, 0, 0, snrTrackTrueNoise(pwr, 6, 500), &DecodeResult{OK: false})
	if !fr.Failed {
		t.Fatal("expected Failed")
	}
	if _, n := snrTrackFrameMeanSNR(fr); n == 0 {
		t.Fatal("failed FSK decode should still return readings")
	}
}

func TestSNRTrackFSKDataHalfFadeAndEdges(t *testing.T) {
	clean := EncodeDataFrame(0, snrTrackTestHeader(), snrTrackTestPayload())
	orig := snrTrackClone(clean)
	half := proto.ChirpSamples + (len(clean)-proto.ChirpSamples)/2
	faded := snrTrackClone(clean)
	scale := math.Pow(10, -10.0/20)
	for i := half; i < len(faded); i++ {
		faded[i] *= scale
	}
	rng := rand.New(rand.NewSource(16))
	_, pwr := snrTrackAddAWGN(clean, 15, rng)
	fadedNoisy := snrTrackClone(faded)
	mfskAddNoiseFromPower(fadedNoisy, pwr, 15, rand.New(rand.NewSource(16)))
	fr := MeasureBlockSNRFSK(fadedNoisy, 0, 0, snrTrackTrueNoise(pwr, 15, 500), nil)
	if len(fr.Blocks) < 2 {
		t.Fatalf("need multiple FSK blocks, got %d", len(fr.Blocks))
	}
	first, _ := snrTrackFrameMeanSNR(SNRTrackFrame{Blocks: fr.Blocks[:1]})
	last, _ := snrTrackFrameMeanSNR(SNRTrackFrame{Blocks: fr.Blocks[len(fr.Blocks)-1:]})
	if !(last < first-3) {
		t.Fatalf("FSK later blocks should read lower: first %.2f last %.2f", first, last)
	}

	silent := make([]float64, len(clean))
	fr = MeasureBlockSNRFSK(silent, 0, 0, SNRTrackNoise{}, nil)
	if len(fr.Blocks) != 1 || fr.Blocks[0].Valid {
		t.Fatal("FSK silence should be invalid")
	}
	fr = MeasureBlockSNRFSK(clean[:100], 0, 0, SNRTrackNoise{}, nil)
	if len(fr.Blocks) != 1 || fr.Blocks[0].Valid {
		t.Fatal("FSK truncated should be invalid")
	}
	nan := snrTrackClone(clean)
	nan[2000] = math.NaN()
	fr = MeasureBlockSNRFSK(nan, 0, 0, SNRTrackNoise{}, nil)
	if len(fr.Blocks) != 1 || fr.Blocks[0].Valid {
		t.Fatal("FSK NaN should be invalid")
	}
	rng = rand.New(rand.NewSource(17))
	noisy, pwr := snrTrackAddAWGN(clean, 10, rng)
	fr = MeasureBlockSNRFSK(noisy, 0, 0, snrTrackTrueNoise(pwr, 10, 2300), nil)
	if _, n := snrTrackFrameMeanSNR(fr); n == 0 {
		t.Fatal("mismatched FSK noise BW should use internal estimate")
	}
	MeasureBlockSNRFSK(clean, 0, 0, SNRTrackNoise{}, nil)
	for i := range clean {
		if clean[i] != orig[i] {
			t.Fatal("MeasureBlockSNRFSK modified caller samples")
		}
	}
}

func TestSNRTrackCtrlAWGN(t *testing.T) {
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		clean, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		for _, snr := range []float64{-5, 5, 15} {
			var errTracked, errInternal, errDD []float64
			nFrames := 6
			for i := 0; i < nFrames; i++ {
				rng := rand.New(rand.NewSource(int64(4000 + int(length)*100 + int(snr+20)*10 + i)))
				noisy, pwr := snrTrackAddAWGN(clean, snr, rng)
				d := FSKCtrlDetection{Length: length, Start: 0, FreqHz: 0}
				noise := snrTrackTrueNoise(pwr, snr, 500)
				fr := MeasureBlockSNRCtrl(noisy, d, noise, nil)
				mean, n := snrTrackFrameMeanSNR(fr)
				if n == 0 {
					t.Fatalf("ctrl %s snr %.0f tracked: no valid blocks", length, snr)
				}
				errTracked = append(errTracked, mean-snr)

				internal := MeasureBlockSNRCtrl(noisy, d, SNRTrackNoise{}, nil)
				imean, in := snrTrackFrameMeanSNR(internal)
				if in == 0 {
					t.Fatalf("ctrl %s snr %.0f internal: no valid blocks", length, snr)
				}
				errInternal = append(errInternal, imean-snr)

				res := &FSKCtrlResult{FSKCtrlDetection: d, Payload: pay}
				dd := MeasureBlockSNRCtrl(noisy, d, noise, res)
				dmean, dn := snrTrackFrameMeanSNR(dd)
				if dn == 0 || !dd.Blocks[0].DecisionDirected {
					t.Fatalf("ctrl %s snr %.0f dd failed", length, snr)
				}
				errDD = append(errDD, dmean-snr)
			}
			if snr >= 5 {
				if e := snrTrackMean(errTracked); math.Abs(e) > 0.5 {
					t.Errorf("ctrl %s snr %.0f tracked error %.2f", length, snr, e)
				}
				if e := snrTrackMean(errDD); math.Abs(e) > 0.5 {
					t.Errorf("ctrl %s snr %.0f dd error %.2f", length, snr, e)
				}
				if e := snrTrackMean(errInternal); math.Abs(e) > 1.5 {
					t.Errorf("ctrl %s snr %.0f internal error %.2f", length, snr, e)
				}
			}
		}
	}
}

func TestSNRTrackCtrlCFOFailedAndEdges(t *testing.T) {
	pay := fskCtrlGoldenShortPayload()
	clean, err := ModulateFSKCtrl(FSKCtrlLengthShort, pay)
	if err != nil {
		t.Fatal(err)
	}
	orig := snrTrackClone(clean)
	for _, cfo := range []float64{50, -50} {
		shifted := mfskShiftClipCFO(clean, cfo)
		rng := rand.New(rand.NewSource(int64(60 + int(cfo))))
		noisy, pwr := snrTrackAddAWGN(shifted, 10, rng)
		d := FSKCtrlDetection{Length: FSKCtrlLengthShort, Start: 0, FreqHz: cfo}
		fr := MeasureBlockSNRCtrl(noisy, d, snrTrackTrueNoise(pwr, 10, 500), &FSKCtrlResult{Payload: pay})
		mean, n := snrTrackFrameMeanSNR(fr)
		if n == 0 {
			t.Fatalf("ctrl cfo %.0f: no valid blocks", cfo)
		}
		if math.Abs(mean-10) > 1.0 {
			t.Errorf("ctrl cfo %.0f mean %.2f", cfo, mean)
		}
	}

	rng := rand.New(rand.NewSource(18))
	noisy, pwr := snrTrackAddAWGN(clean, 8, rng)
	d := FSKCtrlDetection{Length: FSKCtrlLengthShort, Start: 0}
	fr := MeasureBlockSNRCtrl(noisy, d, snrTrackTrueNoise(pwr, 8, 500), &FSKCtrlResult{})
	if !fr.Failed {
		t.Fatal("empty ctrl result should mark Failed")
	}
	if _, n := snrTrackFrameMeanSNR(fr); n == 0 {
		t.Fatal("failed ctrl decode should still return readings")
	}

	// Internal-noise failed path: blocks without sync stay invalid only when
	// tracked noise is missing. Short control has sync at both ends.
	internal := MeasureBlockSNRCtrl(noisy, d, SNRTrackNoise{}, nil)
	if _, n := snrTrackFrameMeanSNR(internal); n == 0 {
		t.Fatal("ctrl sync-only internal noise should yield valid blocks")
	}

	silent := make([]float64, len(clean))
	fr = MeasureBlockSNRCtrl(silent, d, SNRTrackNoise{}, nil)
	if len(fr.Blocks) != 1 || fr.Blocks[0].Valid {
		t.Fatal("ctrl silence invalid")
	}
	fr = MeasureBlockSNRCtrl(clean[:100], d, SNRTrackNoise{}, nil)
	if len(fr.Blocks) != 1 || fr.Blocks[0].Valid {
		t.Fatal("ctrl truncated invalid")
	}
	MeasureBlockSNRCtrl(clean, d, SNRTrackNoise{}, nil)
	for i := range clean {
		if clean[i] != orig[i] {
			t.Fatal("MeasureBlockSNRCtrl modified caller samples")
		}
	}
}

func TestSNRTrackGearLAWGNCFOAndEdges(t *testing.T) {
	h := gearLTestHeader(7, 2, 4)
	payload := gearLTestPayload(4, 9)
	clean, err := ModulateGearL(h, payload)
	if err != nil {
		t.Fatal(err)
	}
	orig := snrTrackClone(clean)
	d := GearLDetection{Start: 0, FreqHz: 0}
	for _, snr := range []float64{-15, -5, 5, 15} {
		var errTracked, errInternal, errDD []float64
		nFrames := 4
		if snr <= -5 {
			nFrames = 6
		}
		for i := 0; i < nFrames; i++ {
			rng := rand.New(rand.NewSource(int64(5000 + int(snr+20)*10 + i)))
			noisy, pwr := snrTrackAddAWGN(clean, snr, rng)
			noise := snrTrackTrueNoise(pwr, snr, 500)
			fr := MeasureBlockSNRGearL(noisy, d, noise, nil)
			mean, n := snrTrackFrameMeanSNR(fr)
			if n == 0 {
				t.Fatalf("gearL snr %.0f tracked: no valid blocks", snr)
			}
			errTracked = append(errTracked, mean-snr)

			internal := MeasureBlockSNRGearL(noisy, d, SNRTrackNoise{}, nil)
			imean, in := snrTrackFrameMeanSNR(internal)
			if in == 0 {
				t.Fatalf("gearL snr %.0f internal: no valid blocks", snr)
			}
			errInternal = append(errInternal, imean-snr)

			res := &GearLResult{GearLDetection: d, Header: h, Payload: payload}
			dd := MeasureBlockSNRGearL(noisy, d, noise, res)
			dmean, dn := snrTrackFrameMeanSNR(dd)
			if dn == 0 || !dd.Blocks[0].DecisionDirected {
				t.Fatalf("gearL snr %.0f dd failed", snr)
			}
			errDD = append(errDD, dmean-snr)
		}
		if snr >= 5 {
			if e := snrTrackMean(errTracked); math.Abs(e) > 0.5 {
				t.Errorf("gearL snr %.0f tracked error %.2f", snr, e)
			}
			if e := snrTrackMean(errDD); math.Abs(e) > 0.5 {
				t.Errorf("gearL snr %.0f dd error %.2f", snr, e)
			}
			if e := snrTrackMean(errInternal); math.Abs(e) > 1.5 {
				t.Errorf("gearL snr %.0f internal error %.2f", snr, e)
			}
		}
	}

	for _, cfo := range []float64{50, -50} {
		shifted := mfskShiftClipCFO(clean, cfo)
		rng := rand.New(rand.NewSource(int64(70 + int(cfo))))
		noisy, pwr := snrTrackAddAWGN(shifted, 10, rng)
		ddet := GearLDetection{Start: 0, FreqHz: cfo}
		fr := MeasureBlockSNRGearL(noisy, ddet, snrTrackTrueNoise(pwr, 10, 500), &GearLResult{Header: h, Payload: payload})
		mean, n := snrTrackFrameMeanSNR(fr)
		if n == 0 {
			t.Fatalf("gearL cfo %.0f: no valid", cfo)
		}
		if math.Abs(mean-10) > 1.0 {
			t.Errorf("gearL cfo %.0f mean %.2f", cfo, mean)
		}
	}

	rng := rand.New(rand.NewSource(19))
	noisy, pwr := snrTrackAddAWGN(clean, 4, rng)
	fr := MeasureBlockSNRGearL(noisy, d, snrTrackTrueNoise(pwr, 4, 500), &GearLResult{})
	if !fr.Failed {
		t.Fatal("empty gear L result should mark Failed")
	}
	if _, n := snrTrackFrameMeanSNR(fr); n == 0 {
		t.Fatal("failed gear L should still return readings")
	}

	half := len(clean) / 2
	faded := snrTrackClone(clean)
	scale := math.Pow(10, -10.0/20)
	for i := half; i < len(faded); i++ {
		faded[i] *= scale
	}
	_, pwr = snrTrackAddAWGN(clean, 15, rand.New(rand.NewSource(20)))
	fadedNoisy := snrTrackClone(faded)
	mfskAddNoiseFromPower(fadedNoisy, pwr, 15, rand.New(rand.NewSource(20)))
	fr = MeasureBlockSNRGearL(fadedNoisy, d, snrTrackTrueNoise(pwr, 15, 500), nil)
	first, _ := snrTrackFrameMeanSNR(SNRTrackFrame{Blocks: fr.Blocks[:1]})
	last, _ := snrTrackFrameMeanSNR(SNRTrackFrame{Blocks: fr.Blocks[len(fr.Blocks)-1:]})
	if !(last < first-3) {
		t.Fatalf("gear L later blocks should read lower: first %.2f last %.2f", first, last)
	}

	nSym := gearLTotalSyms
	spans := snrTrackSymbolSpans(nSym, snrTrackFSK32Block, snrTrackFSK32Half)
	if nSym%snrTrackFSK32Block == 1 {
		last := spans[len(spans)-1]
		if last[1]-last[0] < snrTrackFSK32Block {
			t.Fatalf("gear L remainder of 1 should merge, last %v", last)
		}
	}

	silent := make([]float64, len(clean))
	fr = MeasureBlockSNRGearL(silent, d, SNRTrackNoise{}, nil)
	if len(fr.Blocks) != 1 || fr.Blocks[0].Valid {
		t.Fatal("gear L silence invalid")
	}
	fr = MeasureBlockSNRGearL(clean[:100], d, SNRTrackNoise{}, nil)
	if len(fr.Blocks) != 1 || fr.Blocks[0].Valid {
		t.Fatal("gear L truncated invalid")
	}
	MeasureBlockSNRGearL(clean, d, SNRTrackNoise{}, nil)
	for i := range clean {
		if clean[i] != orig[i] {
			t.Fatal("MeasureBlockSNRGearL modified caller samples")
		}
	}
}

func TestSNRTrackCtrlRemainderExactBlocks(t *testing.T) {
	if fskCtrlShortTotalSyms%snrTrackFSK16Block != 0 || fskCtrlLongTotalSyms%snrTrackFSK16Block != 0 {
		t.Fatal("slow control symbol counts should fill 8-symbol blocks")
	}
	if proto.Gear0FSKSymbols%snrTrackFSK16Block != 0 {
		t.Fatal("16-FSK data symbols should fill 8-symbol blocks")
	}
}
