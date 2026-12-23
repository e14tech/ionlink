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

func TestDataPortAfterConnectOK(t *testing.T) {
	const tries = 50
	for i := 0; i < tries; i++ {
		eng := arq.New(arq.Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true})
		srv, err := Listen(0, 0, eng)
		if err != nil {
			t.Fatal(err)
		}
		cmd, err := net.Dial("tcp", srv.CmdAddr().String())
		if err != nil {
			t.Fatal(err)
		}
		data, err := net.Dial("tcp", srv.DataAddr().String())
		if err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReader(cmd)
		fmt.Fprintf(cmd, "CONNECT KE0AAA KE0BBB\r")
		for {
			s, err := r.ReadString('\r')
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(s) == "OK" {
				break
			}
		}
		if _, err := data.Write([]byte("hello")); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(time.Second)
		for eng.Buffer() != 5 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if eng.Buffer() != 5 {
			t.Fatalf("try %d: buffer %d", i, eng.Buffer())
		}
		cmd.Close()
		data.Close()
		srv.Close()
	}
}

func TestSecondConnectRejected(t *testing.T) {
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
	r := bufio.NewReader(cmd)
	fmt.Fprintf(cmd, "CONNECT KE0AAA KE0BBB\r")
	line, err := r.ReadString('\r')
	if err != nil || strings.TrimSpace(line) != "OK" {
		t.Fatalf("first CONNECT %q %v", line, err)
	}
	fmt.Fprintf(cmd, "CONNECT KE0AAA KE0CCC\r")
	line, err = r.ReadString('\r')
	if err != nil || strings.TrimSpace(line) != "ERR CONNECT session in progress" {
		t.Fatalf("second CONNECT %q %v", line, err)
	}
}
