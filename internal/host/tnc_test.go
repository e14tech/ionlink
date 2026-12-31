package host

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/arq"
)

func TestTNCCommandAndDataPorts(t *testing.T) {
	eng := arq.New(arq.Config{MyCall: "NOCALL", Bandwidth: 2300, Listen: true})
	srv, err := Listen(8300, 8301, eng)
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
		cmd.SetReadDeadline(time.Now().Add(2 * time.Second))
		r := bufio.NewReader(cmd)
		resp, err := r.ReadString('\r')
		if err != nil {
			t.Fatalf("read %s: %v", line, err)
		}
		return strings.TrimSpace(resp)
	}
	if got := send("VERSION"); !strings.Contains(got, "0.7.0-dev") {
		t.Fatalf("VERSION %q", got)
	}
	if got := send("COMP OFF"); got != "OK" {
		t.Fatalf("COMP %q", got)
	}
	if got := send("PTTMODE VOX"); got != "OK" {
		t.Fatalf("PTTMODE %q", got)
	}
	if got := send("MYCALL KE0CPH"); got != "OK" {
		t.Fatalf("MYCALL %q", got)
	}
	if got := send("BW2300"); got != "OK" {
		t.Fatalf("BW %q", got)
	}
	if got := send("LISTEN ON"); got != "OK" {
		t.Fatalf("LISTEN %q", got)
	}
	if got := send("GEAR"); got != "GEAR 5" {
		t.Fatalf("GEAR %q", got)
	}

	if got := send("CONNECT KE0CPH KE0BBB"); got != "OK" {
		t.Fatalf("CONNECT %q", got)
	}
	if got := send("CONNECT KE0CPH KE0CCC"); !strings.HasPrefix(got, "ERR CONNECT") {
		t.Fatalf("second CONNECT %q", got)
	}

	data, err := net.Dial("tcp", srv.DataAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer data.Close()
	if _, err := data.Write([]byte("ping-bytes")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for eng.Buffer() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if eng.Buffer() == 0 {
		t.Fatal("data port did not deliver bytes to the engine")
	}
}

func TestTNCTCPLoopbackTransfer(t *testing.T) {
	a := arq.New(arq.Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 5, MaxRetry: 8})
	b := arq.New(arq.Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 5, MaxRetry: 8})
	sa, err := Listen(8300, 8301, a)
	if err != nil {
		t.Fatal(err)
	}
	defer sa.Close()
	sb, err := Listen(8310, 8311, b)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close()

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			if tx := a.PullTX(); len(tx) > 0 {
				b.PushRX(tx)
			}
			if tx := b.PullTX(); len(tx) > 0 {
				a.PushRX(tx)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()

	cmdA := dialCmd(t, "127.0.0.1:8300")
	defer cmdA.Close()
	cmdB := dialCmd(t, "127.0.0.1:8310")
	defer cmdB.Close()
	mustCmd(t, cmdA, "MYCALL KE0AAA")
	mustCmd(t, cmdB, "MYCALL KE0BBB")
	mustCmd(t, cmdB, "LISTEN ON")
	mustCmd(t, cmdA, "CONNECT KE0AAA KE0BBB")

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if a.State() == arq.StateConnected && b.State() == arq.StateConnected {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if a.State() != arq.StateConnected || b.State() != arq.StateConnected {
		t.Fatalf("link state %s/%s", a.State(), b.State())
	}

	dataA, err := net.Dial("tcp", "127.0.0.1:8301")
	if err != nil {
		t.Fatal(err)
	}
	defer dataA.Close()
	dataB, err := net.Dial("tcp", "127.0.0.1:8311")
	if err != nil {
		t.Fatal(err)
	}
	defer dataB.Close()

	payload := []byte("tnc-loopback-payload")
	if _, err := dataA.Write(payload); err != nil {
		t.Fatal(err)
	}
	_ = dataB.SetReadDeadline(time.Now().Add(30 * time.Second))
	got := make([]byte, len(payload))
	n, err := io.ReadFull(dataB, got)
	if err != nil {
		t.Fatalf("data read n=%d: %v", n, err)
	}
	if string(got) != string(payload) {
		t.Fatalf("got %q", got)
	}
}

func dialCmd(t *testing.T, addr string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	return c
}

func mustCmd(t *testing.T, c net.Conn, line string) {
	t.Helper()
	if _, err := fmt.Fprintf(c, "%s\r", line); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	r := bufio.NewReader(c)
	for {
		resp, err := r.ReadString('\r')
		if err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		resp = strings.TrimSpace(resp)
		if resp == "OK" || strings.HasPrefix(resp, "VERSION") {
			return
		}
		if strings.HasPrefix(resp, "ERR") {
			t.Fatalf("%s -> %q", line, resp)
		}
		// Asynchronous PTT/CONNECTED/BUSY lines may arrive before OK.
	}
}
