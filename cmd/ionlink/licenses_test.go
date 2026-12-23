package main

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/e14tech/ionlink"
)

func TestLicenseOutput(t *testing.T) {
	out := licenseOutput()
	if !strings.Contains(out, ionlink.LicenseText) {
		t.Fatal("output does not contain the full IonLink LICENSE text")
	}
	if !strings.Contains(out, "BSD 3-Clause License") {
		t.Fatal("output does not contain IonLink's BSD 3-Clause License")
	}
	if !strings.Contains(out, "miniaudio") {
		t.Fatal("output does not mention miniaudio")
	}

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	mod := filepath.Join(filepath.Dir(file), "..", "..", "go.mod")
	f, err := os.Open(mod)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	inRequire := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "require (" {
			inRequire = true
			continue
		}
		if inRequire && line == ")" {
			break
		}
		if !inRequire {
			if strings.HasPrefix(line, "require ") {
				fields := strings.Fields(line)
				if len(fields) >= 2 && !strings.Contains(out, fields[1]) {
					t.Fatalf("output does not mention compiled module %s", fields[1])
				}
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 1 {
			continue
		}
		if !strings.Contains(out, fields[0]) {
			t.Fatalf("output does not mention compiled module %s", fields[0])
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
}
