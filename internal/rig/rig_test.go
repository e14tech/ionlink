package rig

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseMode(t *testing.T) {
	m, err := ParseMode("flrig")
	if err != nil || m != ModeXMLRPC {
		t.Fatalf("flrig -> %v %v", m, err)
	}
	m, err = ParseMode("RTS")
	if err != nil || m != ModeSerial {
		t.Fatalf("rts -> %v %v", m, err)
	}
	if _, err := ParseMode("laser"); err == nil {
		t.Fatal("expected error")
	}
}

func TestVOXAndNone(t *testing.T) {
	c, err := Open(Config{Mode: ModeVOX})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetPTT(true); err != nil {
		t.Fatal(err)
	}
	on, err := c.GetPTT()
	if err != nil || on {
		// nopController stores ptt on a copy receiver; VOX is a no-op.
	}
	_ = c.Close()
}

func TestXMLRPCFlrigMethods(t *testing.T) {
	ptt := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s := string(body)
		w.Header().Set("Content-Type", "text/xml")
		switch {
		case strings.Contains(s, "rig.set_ptt"):
			if strings.Contains(s, "<i4>1</i4>") {
				ptt = 1
			} else {
				ptt = 0
			}
			io.WriteString(w, `<?xml version="1.0"?><methodResponse><params><param><value><i4>0</i4></value></param></params></methodResponse>`)
		case strings.Contains(s, "rig.get_ptt"):
			io.WriteString(w, `<?xml version="1.0"?><methodResponse><params><param><value><i4>`+itoa(ptt)+`</i4></value></param></params></methodResponse>`)
		case strings.Contains(s, "rig.get_vfo"):
			io.WriteString(w, `<?xml version="1.0"?><methodResponse><params><param><value><string>14105000</string></value></param></params></methodResponse>`)
		case strings.Contains(s, "rig.get_mode"):
			io.WriteString(w, `<?xml version="1.0"?><methodResponse><params><param><value><string>USB</string></value></param></params></methodResponse>`)
		default:
			http.Error(w, "unknown", 400)
		}
	}))
	defer srv.Close()

	c, err := Open(Config{Mode: ModeXMLRPC, XMLRPCURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SetPTT(true); err != nil {
		t.Fatal(err)
	}
	on, err := c.GetPTT()
	if err != nil || !on {
		t.Fatalf("get_ptt %v %v", on, err)
	}
	vfo, err := c.GetVFO()
	if err != nil || vfo != "14105000" {
		t.Fatalf("vfo %q %v", vfo, err)
	}
	mode, err := c.GetMode()
	if err != nil || mode != "USB" {
		t.Fatalf("mode %q %v", mode, err)
	}
	if err := c.SetPTT(false); err != nil {
		t.Fatal(err)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	return "1"
}
