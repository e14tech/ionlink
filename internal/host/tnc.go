// Package host implements the IonLink TCP TNC: ASCII commands on port 8300
// and a binary data stream on port 8301.
package host

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/e14tech/ionlink/internal/arq"
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/rig"
)

// Server is a VARA/ARDOP-inspired host interface.
type Server struct {
	Engine *arq.Engine

	cmdLn  net.Listener
	dataLn net.Listener

	mu       sync.Mutex
	cmdConn  net.Conn
	dataConn net.Conn
	closed   bool
	stop     chan struct{}

	Rig     rig.Controller
	PTTMode string
}

// Listen starts the command and data ports. dataPort 0 means cmdPort+1.
func Listen(cmdPort, dataPort int, eng *arq.Engine) (*Server, error) {
	if dataPort == 0 && cmdPort != 0 {
		dataPort = cmdPort + 1
	}
	cmdLn, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", cmdPort))
	if err != nil {
		return nil, err
	}
	dataLn, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", dataPort))
	if err != nil {
		cmdLn.Close()
		return nil, err
	}
	s := &Server{Engine: eng, cmdLn: cmdLn, dataLn: dataLn, stop: make(chan struct{})}
	eng.SetOnEvent(func(ev arq.Event) { s.Notify(ev.Line) })
	go s.serveCmd()
	go s.serveData()
	go s.pumpLoop()
	return s, nil
}

// Close shuts down listeners.
func (s *Server) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.stop)
	}
	s.mu.Unlock()
	if s.cmdLn != nil {
		s.cmdLn.Close()
	}
	if s.dataLn != nil {
		s.dataLn.Close()
	}
	return nil
}

func (s *Server) pumpLoop() {
	t := time.NewTicker(15 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.PumpRX()
		}
	}
}

// CmdAddr returns the command listener address.
func (s *Server) CmdAddr() net.Addr { return s.cmdLn.Addr() }

// DataAddr returns the data listener address.
func (s *Server) DataAddr() net.Addr { return s.dataLn.Addr() }

func (s *Server) serveCmd() {
	for {
		c, err := s.cmdLn.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.cmdConn = c
		s.mu.Unlock()
		go s.handleCmd(c)
	}
}

func (s *Server) serveData() {
	for {
		c, err := s.dataLn.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.dataConn = c
		s.mu.Unlock()
		go s.handleData(c)
	}
}

func (s *Server) handleCmd(c net.Conn) {
	defer c.Close()
	sc := bufio.NewScanner(c)
	sc.Split(scanCRLF)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		resp := s.exec(line)
		if resp != "" {
			fmt.Fprintf(c, "%s\r", resp)
		}
	}
}

func (s *Server) handleData(c net.Conn) {
	defer c.Close()
	buf := make([]byte, 2048)
	for {
		n, err := c.Read(buf)
		if n > 0 {
			s.Engine.Write(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

// Notify writes an async status line to the command client.
func (s *Server) Notify(line string) {
	s.mu.Lock()
	c := s.cmdConn
	s.mu.Unlock()
	if c != nil {
		fmt.Fprintf(c, "%s\r", line)
	}
}

// PumpRX copies engine receive bytes to the data client.
func (s *Server) PumpRX() {
	s.mu.Lock()
	c := s.dataConn
	s.mu.Unlock()
	if c == nil {
		return
	}
	buf := make([]byte, 2048)
	for {
		n := s.Engine.Read(buf)
		if n == 0 {
			return
		}
		if _, err := c.Write(buf[:n]); err != nil {
			return
		}
	}
}

func (s *Server) exec(line string) string {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	cmd := strings.ToUpper(fields[0])
	switch cmd {
	case "VERSION":
		return "VERSION " + proto.Version
	case "MYCALL":
		if len(fields) < 2 {
			return "ERR MYCALL"
		}
		call := strings.ToUpper(fields[1])
		if _, err := phy.PackFSKCtrlCallsign(call); err != nil {
			return "ERR MYCALL"
		}
		s.Engine.SetCall(call)
		return "OK"
	case "BW500":
		s.Engine.SetBandwidth(500)
		return "OK"
	case "BW2300":
		s.Engine.SetBandwidth(2300)
		return "OK"
	case "LISTEN":
		if len(fields) < 2 {
			return "ERR LISTEN"
		}
		on := strings.ToUpper(fields[1]) == "ON"
		s.Engine.SetListen(on)
		return "OK"
	case "CONNECT":
		if len(fields) < 3 {
			return "ERR CONNECT"
		}
		src, dst := strings.ToUpper(fields[1]), strings.ToUpper(fields[2])
		if _, err := phy.PackFSKCtrlCallsign(src); err != nil {
			return "ERR CONNECT"
		}
		if _, err := phy.PackFSKCtrlCallsign(dst); err != nil {
			return "ERR CONNECT"
		}
		if err := s.Engine.Connect(src, dst); err != nil {
			return "ERR CONNECT " + err.Error()
		}
		return "OK"
	case "APPSIG":
		if len(fields) < 2 {
			return "ERR APPSIG"
		}
		on := strings.ToUpper(fields[1])
		if on != "ON" && on != "OFF" {
			return "ERR APPSIG"
		}
		s.Engine.SetAppSig(on == "ON")
		return "OK"
	case "DISCONNECT":
		s.Engine.Disconnect()
		return "OK"
	case "PING":
		if err := s.Engine.Ping(); err != nil {
			return "ERR PING " + err.Error()
		}
		return "OK"
	case "ABORT":
		s.Engine.Abort()
		return "OK"
	case "BUFFER":
		return "BUFFER " + strconv.Itoa(s.Engine.Buffer())
	case "GEAR":
		return "GEAR " + proto.GearLabel(s.Engine.Gear())
	case "SNR":
		return fmt.Sprintf("SNR %.1f", s.Engine.SNR())
	case "COMP":
		if len(fields) < 2 {
			if s.Engine.Compressed() {
				return "COMP 1"
			}
			return "COMP 0"
		}
		on := strings.ToUpper(fields[1]) == "ON" || fields[1] == "1"
		s.Engine.SetCompress(on)
		return "OK"
	case "PTT":
		if len(fields) < 2 {
			return "ERR PTT"
		}
		on := strings.ToUpper(fields[1]) == "ON"
		if s.Rig != nil {
			if err := s.Rig.SetPTT(on); err != nil {
				return "ERR PTT " + err.Error()
			}
		}
		if on {
			return "PTT ON"
		}
		return "PTT OFF"
	case "PTTMODE":
		if len(fields) < 2 {
			if s.PTTMode == "" {
				return "PTTMODE NONE"
			}
			return "PTTMODE " + strings.ToUpper(s.PTTMode)
		}
		mode, err := rig.ParseMode(fields[1])
		if err != nil {
			return "ERR PTTMODE"
		}
		s.PTTMode = string(mode)
		return "OK"
	case "VFO":
		if s.Rig == nil {
			return "ERR VFO"
		}
		v, err := s.Rig.GetVFO()
		if err != nil {
			return "ERR VFO"
		}
		return "VFO " + v
	case "RIGMODE":
		if s.Rig == nil {
			return "ERR RIGMODE"
		}
		v, err := s.Rig.GetMode()
		if err != nil {
			return "ERR RIGMODE"
		}
		return "RIGMODE " + v
	default:
		return "ERR UNKNOWN"
	}
}

// scanCRLF splits command lines on CR, LF, or CRLF.
func scanCRLF(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	for i, b := range data {
		if b == '\n' || b == '\r' {
			adv := i + 1
			if b == '\r' && adv < len(data) && data[adv] == '\n' {
				adv++
			}
			return adv, data[:i], nil
		}
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

// Drain reads leftover command bytes; used by tests.
func Drain(r io.Reader) string {
	b, _ := io.ReadAll(r)
	return string(b)
}
