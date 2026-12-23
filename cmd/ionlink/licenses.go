package main

import (
	"bufio"
	"fmt"
	"io"
	"runtime"
	"strings"
	"text/tabwriter"

	"github.com/e14tech/ionlink"
	"github.com/e14tech/ionlink/internal/proto"
)

const licenseSummarySep = "--------"

func printLicenses(w io.Writer) {
	fmt.Fprint(w, licenseOutput())
}

func printVersion(w io.Writer) {
	fmt.Fprint(w, versionOutput())
}

func licenseOutput() string {
	var b strings.Builder
	fmt.Fprintf(&b, "IonLink %s, BSD-3-Clause\n", proto.Version)
	fmt.Fprintf(&b, "%s\n", ionlinkCopyright())
	b.WriteByte('\n')
	b.WriteString(builtWithSummary(false))
	b.WriteByte('\n')
	b.WriteString(licenseSummarySep)
	b.WriteByte('\n')
	b.WriteByte('\n')
	b.WriteString(ionlink.LicenseText)
	if !strings.HasSuffix(ionlink.LicenseText, "\n") {
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	b.WriteString(ionlink.ThirdPartyLicenses)
	if !strings.HasSuffix(ionlink.ThirdPartyLicenses, "\n") {
		b.WriteByte('\n')
	}
	return b.String()
}

func versionOutput() string {
	var b strings.Builder
	fmt.Fprintf(&b, "IonLink %s\n", proto.Version)
	fmt.Fprintf(&b, "%s\n", ionlinkCopyright())
	b.WriteString("License: BSD-3-Clause\n")
	b.WriteByte('\n')
	b.WriteString(builtWithSummary(true))
	b.WriteByte('\n')
	b.WriteString("Run ionlink -licenses for the full list and license texts.\n")
	return b.String()
}

func builtWithSummary(short bool) string {
	var b strings.Builder
	b.WriteString("Built with:\n")
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "component\tversion\tlicense")
	rows := componentRows(ionlink.ThirdPartyLicenses)
	if short {
		rows = shortRows(rows)
	}
	for _, row := range rows {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", row.name, row.version, row.license)
	}
	_ = tw.Flush()
	return b.String()
}

func shortRows(rows []licenseRow) []licenseRow {
	direct := directModules(ionlink.GoMod)
	var out []licenseRow
	for _, row := range rows {
		switch {
		case row.name == "Go runtime and standard library":
			row.name = "Go"
			out = append(out, row)
		case direct[row.name] || row.name == "miniaudio":
			out = append(out, row)
		}
	}
	return out
}

func directModules(gomod string) map[string]bool {
	out := make(map[string]bool)
	inRequire := false
	sc := bufio.NewScanner(strings.NewReader(gomod))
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
				if len(fields) >= 2 {
					out[fields[1]] = true
				}
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 1 {
			out[fields[0]] = true
		}
	}
	return out
}

func ionlinkCopyright() string {
	sc := bufio.NewScanner(strings.NewReader(ionlink.LicenseText))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "Copyright") {
			return line
		}
	}
	return "Copyright Josh Ernzen (KE0CPH) / e14tech"
}

type licenseRow struct {
	name, version, license string
}

func componentRows(text string) []licenseRow {
	var out []licenseRow
	var row licenseRow
	flush := func() {
		if row.name == "" {
			return
		}
		if row.name == "Go runtime and standard library" {
			row.version = runtime.Version()
		}
		out = append(out, row)
		row = licenseRow{}
	}
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "Name:"):
			flush()
			row.name = strings.TrimSpace(strings.TrimPrefix(line, "Name:"))
		case strings.HasPrefix(line, "Version:"):
			row.version = strings.TrimSpace(strings.TrimPrefix(line, "Version:"))
		case strings.HasPrefix(line, "License:"):
			row.license = strings.TrimSpace(strings.TrimPrefix(line, "License:"))
		case strings.HasPrefix(line, "Notes:") || strings.HasPrefix(line, "Source:"):
			flush()
		}
	}
	flush()
	return out
}

func licenseSummary(out string) string {
	if i := strings.Index(out, "\n"+licenseSummarySep+"\n"); i >= 0 {
		return out[:i]
	}
	return out
}
