package phy

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"sort"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

func snrTrackSweepEnabled(t *testing.T) {
	t.Helper()
	if os.Getenv("IONLINK_SNRTRACK_SWEEP") != "1" {
		t.Skip("set IONLINK_SNRTRACK_SWEEP=1 to run")
	}
}

func TestSNRTrackSweep(t *testing.T) {
	snrTrackSweepEnabled(t)
	if _, err := os.Stat("../../internal/channel/longtrace.go"); err == nil {
		t.Log("longtrace.go is present; this sweep still reports AWGN/CFO. Combined long-trace calibration is a later integration step.")
	} else {
		t.Log("fading calibration awaits the combined code with long traces (internal/channel/longtrace.go is absent)")
	}

	levels := []float64{-5, 0, 5, 10, 15}
	cfos := []float64{0, 50, -50}
	payload := snrTrackTestPayload()

	type row struct {
		family string
		snr    float64
		cfo    float64
		mode   string
		err    []float64
		exist  []float64
		inval  int
		total  int
	}
	printRows := func(rows []row) {
		t.Logf("%-16s %5s %5s %-8s %8s %8s %8s %8s %8s", "family", "snr", "cfo", "mode", "medErr", "medAbs", "p90Abs", "invFrac", "exist")
		for _, r := range rows {
			med, mad, p90 := snrTrackSweepStats(r.err)
			exist := math.NaN()
			if len(r.exist) > 0 {
				exist = snrTrackMedian(r.exist)
			}
			inv := 0.0
			if r.total > 0 {
				inv = float64(r.inval) / float64(r.total)
			}
			t.Logf("%-16s %5.0f %5.0f %-8s %8.2f %8.2f %8.2f %8.2f %8.2f", r.family, r.snr, r.cfo, r.mode, med, mad, p90, inv, exist)
		}
	}

	var rows []row
	for _, snr := range levels {
		for _, cfo := range cfos {
			for _, gear := range []int{2, 3, 5, 6, 7, 8, 9, 10} {
				clean := EncodeDataFrame(gear, snrTrackTestHeader(), payload)
				var ePilot, eDD, eInt, eExist []float64
				invP, invD, invI, tot := 0, 0, 0, 0
				for trial := 0; trial < 8; trial++ {
					audio := clean
					if cfo != 0 {
						audio = channel.Apply(clean, channel.Config{CFOHz: cfo, NoAWGN: true, Seed: int64(trial + 1)})
					}
					rng := rand.New(rand.NewSource(int64(8000 + gear*50 + trial)))
					noisy, pwr := snrTrackAddAWGN(audio, snr, rng)
					lead := make([]float64, 1200)
					buf := append(append([]float64{}, lead...), noisy...)
					det := sync.Detect(buf, 0.15)
					exist := math.NaN()
					if det.Found && det.SNRValid {
						exist = det.SNRDb - snr
					}
					noise := snrTrackTrueNoise(pwr, snr, proto.Gears[gear].BWHz)
					pilot := MeasureBlockSNROFDM(noisy, 0, gear, cfo, noise, nil)
					tot++
					if mean, n := snrTrackFrameMeanSNR(pilot); n == 0 {
						invP++
					} else {
						ePilot = append(ePilot, mean-snr)
					}
					dd := MeasureBlockSNROFDM(noisy, 0, gear, cfo, noise, snrTrackDecodedFromEncode(gear, payload))
					if mean, n := snrTrackFrameMeanSNR(dd); n == 0 {
						invD++
					} else {
						eDD = append(eDD, mean-snr)
					}
					internal := MeasureBlockSNROFDM(noisy, 0, gear, cfo, SNRTrackNoise{}, nil)
					if mean, n := snrTrackFrameMeanSNR(internal); n == 0 {
						invI++
					} else {
						eInt = append(eInt, mean-snr)
					}
					if !math.IsNaN(exist) {
						eExist = append(eExist, exist)
					}
				}
				fam := fmt.Sprintf("ofdm-g%d", gear)
				rows = append(rows,
					row{fam, snr, cfo, "pilot", ePilot, eExist, invP, tot},
					row{fam, snr, cfo, "dd", eDD, eExist, invD, tot},
					row{fam, snr, cfo, "internal", eInt, eExist, invI, tot},
				)
			}

			cleanFSK := EncodeDataFrame(1, snrTrackTestHeader(), payload)
			var eP, eD, eI, eE []float64
			invP, invD, invI, tot := 0, 0, 0, 0
			for trial := 0; trial < 8; trial++ {
				audio := cleanFSK
				if cfo != 0 {
					audio = channel.Apply(cleanFSK, channel.Config{CFOHz: cfo, NoAWGN: true, Seed: int64(trial + 3)})
				}
				rng := rand.New(rand.NewSource(int64(9000 + trial)))
				noisy, pwr := snrTrackAddAWGN(audio, snr, rng)
				lead := make([]float64, 1200)
				buf := append(append([]float64{}, lead...), noisy...)
				det := sync.Detect(buf, 0.15)
				exist := math.NaN()
				if det.Found && det.SNRValid {
					exist = det.SNRDb - snr
				}
				noise := snrTrackTrueNoise(pwr, snr, 500)
				pilot := MeasureBlockSNRFSK(noisy, 0, cfo, noise, nil)
				tot++
				if mean, n := snrTrackFrameMeanSNR(pilot); n == 0 {
					invP++
				} else {
					eP = append(eP, mean-snr)
				}
				dd := MeasureBlockSNRFSK(noisy, 0, cfo, noise, snrTrackDecodedFromEncode(1, payload))
				if mean, n := snrTrackFrameMeanSNR(dd); n == 0 {
					invD++
				} else {
					eD = append(eD, mean-snr)
				}
				internal := MeasureBlockSNRFSK(noisy, 0, cfo, SNRTrackNoise{}, nil)
				if mean, n := snrTrackFrameMeanSNR(internal); n == 0 {
					invI++
				} else {
					eI = append(eI, mean-snr)
				}
				if !math.IsNaN(exist) {
					eE = append(eE, exist)
				}
			}
			rows = append(rows,
				row{"fsk-data", snr, cfo, "pilot", eP, eE, invP, tot},
				row{"fsk-data", snr, cfo, "dd", eD, eE, invD, tot},
				row{"fsk-data", snr, cfo, "internal", eI, eE, invI, tot},
			)

			for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
				pay := fskCtrlGoldenShortPayload()
				if length == FSKCtrlLengthLong {
					pay = fskCtrlGoldenLongPayload()
				}
				clean, err := ModulateFSKCtrl(length, pay)
				if err != nil {
					t.Fatal(err)
				}
				var eSync, eDD, eInt, eExist []float64
				invS, invD, invI, tot := 0, 0, 0, 0
				for trial := 0; trial < 8; trial++ {
					audio := clean
					if cfo != 0 {
						audio = mfskShiftClipCFO(clean, cfo)
					}
					rng := rand.New(rand.NewSource(int64(9100 + int(length)*20 + trial)))
					noisy, pwr := snrTrackAddAWGN(audio, snr, rng)
					d := FSKCtrlDetection{Length: length, Start: 0, FreqHz: cfo}
					existSNR, existOK := fskCtrlEstimateSNR(length, fskCtrlDemodSymbolEnergiesSNR(noisy, 0, length.TotalSyms(), cfo), nil)
					noise := snrTrackTrueNoise(pwr, snr, 500)
					syncFr := MeasureBlockSNRCtrl(noisy, d, noise, nil)
					tot++
					if mean, n := snrTrackFrameMeanSNR(syncFr); n == 0 {
						invS++
					} else {
						eSync = append(eSync, mean-snr)
					}
					dd := MeasureBlockSNRCtrl(noisy, d, noise, &FSKCtrlResult{Payload: pay})
					if mean, n := snrTrackFrameMeanSNR(dd); n == 0 {
						invD++
					} else {
						eDD = append(eDD, mean-snr)
					}
					internal := MeasureBlockSNRCtrl(noisy, d, SNRTrackNoise{}, nil)
					if mean, n := snrTrackFrameMeanSNR(internal); n == 0 {
						invI++
					} else {
						eInt = append(eInt, mean-snr)
					}
					if existOK {
						eExist = append(eExist, existSNR-snr)
					}
				}
				fam := "ctrl-" + length.String()
				rows = append(rows,
					row{fam, snr, cfo, "sync", eSync, eExist, invS, tot},
					row{fam, snr, cfo, "dd", eDD, eExist, invD, tot},
					row{fam, snr, cfo, "internal", eInt, eExist, invI, tot},
				)
			}

			h := gearLTestHeader(1, 1, 4)
			payL := gearLTestPayload(4, 2)
			cleanL, err := ModulateGearL(h, payL)
			if err != nil {
				t.Fatal(err)
			}
			var eSync, eDD, eInt, eExist []float64
			invS, invD, invI, tot := 0, 0, 0, 0
			for trial := 0; trial < 6; trial++ {
				audio := cleanL
				if cfo != 0 {
					audio = mfskShiftClipCFO(cleanL, cfo)
				}
				rng := rand.New(rand.NewSource(int64(9300 + trial)))
				noisy, pwr := snrTrackAddAWGN(audio, snr, rng)
				d := GearLDetection{Start: 0, FreqHz: cfo}
				existSNR, existOK := gearLEstimateSNR(gearLDemodSymbolEnergies(noisy, 0, gearLTotalSyms, cfo, true), nil)
				noise := snrTrackTrueNoise(pwr, snr, 500)
				syncFr := MeasureBlockSNRGearL(noisy, d, noise, nil)
				tot++
				if mean, n := snrTrackFrameMeanSNR(syncFr); n == 0 {
					invS++
				} else {
					eSync = append(eSync, mean-snr)
				}
				dd := MeasureBlockSNRGearL(noisy, d, noise, &GearLResult{Header: h, Payload: payL})
				if mean, n := snrTrackFrameMeanSNR(dd); n == 0 {
					invD++
				} else {
					eDD = append(eDD, mean-snr)
				}
				internal := MeasureBlockSNRGearL(noisy, d, SNRTrackNoise{}, nil)
				if mean, n := snrTrackFrameMeanSNR(internal); n == 0 {
					invI++
				} else {
					eInt = append(eInt, mean-snr)
				}
				if existOK {
					eExist = append(eExist, existSNR-snr)
				}
			}
			rows = append(rows,
				row{"gear-l", snr, cfo, "sync", eSync, eExist, invS, tot},
				row{"gear-l", snr, cfo, "dd", eDD, eExist, invD, tot},
				row{"gear-l", snr, cfo, "internal", eInt, eExist, invI, tot},
			)
		}
	}
	printRows(rows)
}

func snrTrackSweepStats(err []float64) (med, mad, p90 float64) {
	if len(err) == 0 {
		return math.NaN(), math.NaN(), math.NaN()
	}
	med = snrTrackMedian(err)
	abs := make([]float64, len(err))
	for i, v := range err {
		abs[i] = math.Abs(v)
	}
	mad = snrTrackMedian(abs)
	sort.Float64s(abs)
	idx := int(math.Ceil(0.90*float64(len(abs)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(abs) {
		idx = len(abs) - 1
	}
	p90 = abs[idx]
	return med, mad, p90
}

func snrTrackMedian(v []float64) float64 {
	if len(v) == 0 {
		return math.NaN()
	}
	cp := append([]float64(nil), v...)
	sort.Float64s(cp)
	n := len(cp)
	if n%2 == 1 {
		return cp[n/2]
	}
	return 0.5 * (cp[n/2-1] + cp[n/2])
}
