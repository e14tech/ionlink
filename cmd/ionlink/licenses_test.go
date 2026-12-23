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
	rows := componentRows(ionlink.ThirdPartyLicenses)
	if got, want := tableDataRows(table), len(rows); got != want {
		t.Fatalf("full table has %d rows, want every THIRD_PARTY_LICENSES entry (%d)", got, want)
	}
	for _, row := range rows {
		if !tableHas(table, row.name) {
			t.Fatalf("full table is missing %s", row.name)
		}
	}
	if !tableRowHas(table, "Go runtime and standard library", runtime.Version()) {
		t.Fatalf("full table Go row does not show runtime.Version() %s", runtime.Version())
	}
	checkGoModModules(t, table)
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
	if got := tableDataRows(table); got != 4 {
		t.Fatalf("short table has %d rows, want 4", got)
	}
	if !tableRowHas(table, "Go", runtime.Version()) {
		t.Fatalf("short table Go row does not show runtime.Version() %s", runtime.Version())
	}
	if tableHas(table, "Go runtime and standard library") {
		t.Fatal("short table should name the Go row just Go")
	}
	if !tableHas(table, "miniaudio") {
		t.Fatal("short table does not mention miniaudio")
	}
	checkGoModModules(t, table)
	if !strings.HasSuffix(out, "Run ionlink -licenses for the full list and license texts.\n") {
		t.Fatal("-version output is missing the full-list hint")
	}
}

func checkGoModModules(t *testing.T, table string) {
	t.Helper()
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
					if !tableRowHas(table, fields[1], fields[2]) {
						t.Fatalf("table row for %s does not show version %s", fields[1], fields[2])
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
		if !tableRowHas(table, fields[0], fields[1]) {
			t.Fatalf("table row for %s does not show version %s", fields[0], fields[1])
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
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

func tableDataRows(table string) int {
	n := 0
	for _, line := range strings.Split(table, "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "component") {
			continue
		}
		n++
	}
	return n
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
