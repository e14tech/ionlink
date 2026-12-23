package main

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"github.com/e14tech/ionlink"
	"github.com/e14tech/ionlink/internal/proto"
)

func printLicenses(w io.Writer) {
	fmt.Fprint(w, licenseOutput())
}

func licenseOutput() string {
	var b strings.Builder
	fmt.Fprintf(&b, "IonLink %s\n", proto.Version)
	fmt.Fprintf(&b, "%s\n", ionlinkCopyright())
	fmt.Fprintf(&b, "BSD-3-Clause\n")
	for _, line := range componentSummary(ionlink.ThirdPartyLicenses) {
		fmt.Fprintf(&b, "%s\n", line)
	}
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

func componentSummary(text string) []string {
	var out []string
	var name, version, license string
	flush := func() {
		if name == "" {
			return
		}
		out = append(out, strings.TrimSpace(name+" "+version+" "+license))
		name, version, license = "", "", ""
	}
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "Name:"):
			flush()
			name = strings.TrimSpace(strings.TrimPrefix(line, "Name:"))
		case strings.HasPrefix(line, "Version:"):
			version = strings.TrimSpace(strings.TrimPrefix(line, "Version:"))
		case strings.HasPrefix(line, "License:"):
			license = strings.TrimSpace(strings.TrimPrefix(line, "License:"))
		case license != "" && strings.HasPrefix(line, "          "):
			license += " " + strings.TrimSpace(line)
		case strings.HasPrefix(line, "Source:"):
			flush()
		}
	}
	flush()
	return out
}
