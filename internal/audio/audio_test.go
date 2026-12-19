package audio

import "testing"

func TestPeriodClamp(t *testing.T) {
	if clampPeriod(0) != DefaultPeriodMs {
		t.Fatal("default period")
	}
	if clampPeriod(5) != MinPeriodMs {
		t.Fatal("min period")
	}
	if clampPeriod(80) != MaxPeriodMs {
		t.Fatal("max period")
	}
	if clampPeriod(30) != 30 {
		t.Fatal("30 ms")
	}
}

func TestStubOrList(t *testing.T) {
	if !Available() {
		if _, err := List(); err == nil {
			t.Fatal("stub List should fail")
		}
		if _, err := Open(Config{}); err == nil {
			t.Fatal("stub Open should fail")
		}
		return
	}
	// Live backend: listing may fail on a headless CI box with no sound
	// server, which is acceptable. The call itself must not panic.
	_, _ = List()
}
