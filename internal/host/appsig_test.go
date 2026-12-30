package host

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/arq"
)

func TestAppSigAndCallsignValidation(t *testing.T) {
	eng := arq.New(arq.Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true})
	srv, err := Listen(0, 0, eng)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cmd, err := net.Dial("tcp", srv.CmdAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer cmd.Close()
	_ = cmd.SetDeadline(time.Now().Add(3 * time.Second))
	send := func(line string) string {
		if _, err := fmt.Fprintf(cmd, "%s\r", line); err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReader(cmd)
		resp, err := r.ReadString('\r')
		if err != nil {
			t.Fatalf("read %s: %v", line, err)
		}
		return strings.TrimSpace(resp)
	}
	if got := send("MYCALL !!!"); got != "ERR MYCALL" {
		t.Fatalf("MYCALL %q", got)
	}
	if got := send("MYCALL KE0AAA"); got != "OK" {
		t.Fatalf("MYCALL %q", got)
	}
	if got := send("CONNECT KE0AAA !!!"); got != "ERR CONNECT" {
		t.Fatalf("CONNECT %q", got)
	}
	if got := send("CONNECT KE0AAA CQ"); got != "ERR CONNECT" {
		t.Fatalf("CONNECT CQ %q", got)
	}
	if got := send("APPSIG ON"); got != "OK" {
		t.Fatalf("APPSIG %q", got)
	}
	if got := send("APPSIG OFF"); got != "OK" {
		t.Fatalf("APPSIG %q", got)
	}
}
