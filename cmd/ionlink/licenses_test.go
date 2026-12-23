package main

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/e14tech/ionlink"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestLicenseOutput(t *testing.T) {
	out := licenseOutput()
	if !strings.Contains(out, ionlink.LicenseText) {
		t.Fatal("output does not contain the full IonLink LICENSE text")
	}
	if !strings.Contains(out, "BSD 3-Clause License") {
		t.Fatal("output does not contain IonLink's BSD 3-Clause License")
	}

	summary := licenseSummary(out)
	if !strings.Contains(summary, "Built with:") {
		t.Fatal("summary does not contain the Built with table")
	}
	if !strings.Contains(summary, "component") || !strings.Contains(summary, "version") || !strings.Contains(summary, "license") {
		t.Fatal("summary table is missing the header row")
	}
	for _, line := range strings.Split(summary, "\n") {
		if len(line) > 100 {
			t.Fatalf("summary line longer than 100 columns: %q", line)
		}
	}

	table := summaryTable(summary)
	if !tableHas(table, "Go") {
		t.Fatal("summary table does not mention Go")
	}
	if !tableRowHas(table, "Go runtime and standard library", runtime.Version()) {
		t.Fatalf("summary table Go row does not show runtime.Version() %s", runtime.Version())
	}
	if !tableHas(table, "miniaudio") {
		t.Fatal("summary table does not mention miniaudio")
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
				if len(fields) >= 3 {
					if !tableHas(table, fields[1]) {
						t.Fatalf("summary table does not mention compiled module %s", fields[1])
					}
					if !tableRowHas(table, fields[1], fields[2]) {
						t.Fatalf("summary table row for %s does not show version %s", fields[1], fields[2])
					}
				}
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if !tableHas(table, fields[0]) {
			t.Fatalf("summary table does not mention compiled module %s", fields[0])
		}
		if !tableRowHas(table, fields[0], fields[1]) {
			t.Fatalf("summary table row for %s does not show version %s", fields[0], fields[1])
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestVersionOutput(t *testing.T) {
	out := versionOutput()
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	wantFirst := "IonLink " + proto.Version
	if len(lines) == 0 || lines[0] != wantFirst {
		t.Fatalf("first line = %q, want %q", lines[0], wantFirst)
	}
	if strings.Contains(out, ionlink.LicenseText) {
		t.Fatal("-version output must not include the full LICENSE text")
	}
	if strings.Contains(out, ionlink.ThirdPartyLicenses) {
		t.Fatal("-version output must not include the full THIRD_PARTY_LICENSES text")
	}
	table := summaryTable(out)
	if table == "" {
		t.Fatal("-version output does not contain the Built with table")
	}
	if table != summaryTable(licenseSummary(licenseOutput())) {
		t.Fatal("-version table differs from -licenses table")
	}
	if !tableHas(table, "Go") || !tableHas(table, "miniaudio") {
		t.Fatal("-version table is missing Go or miniaudio")
	}
	if !strings.HasSuffix(out, "Run ionlink -licenses for the full license texts.\n") {
		t.Fatal("-version output is missing the full-texts hint")
	}
}

func summaryTable(summary string) string {
	i := strings.Index(summary, "Built with:\n")
	if i < 0 {
		return ""
	}
	rest := summary[i+len("Built with:\n"):]
	var lines []string
	for _, line := range strings.Split(rest, "\n") {
		if line == "" {
			break
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func tableHas(table, needle string) bool {
	for _, line := range strings.Split(table, "\n") {
		if strings.Contains(line, needle) {
			return true
		}
	}
	return false
}

func tableRowHas(table, name, version string) bool {
	for _, line := range strings.Split(table, "\n") {
		if strings.Contains(line, name) && strings.Contains(line, version) {
			return true
		}
	}
	return false
}
