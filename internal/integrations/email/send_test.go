package email

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// A server that accepts the connection and then says nothing must not hold the
// caller: the conversation is cut off at sendTimeout.
func TestSendGivesUpOnASilentServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close() // held open, never answered
		}
	}()
	old := sendTimeout
	sendTimeout = 300 * time.Millisecond
	defer func() { sendTimeout = old }()

	addr := ln.Addr().(*net.TCPAddr)
	n := &Notifier{Cfg: config.EmailConfig{To: "a@example.com", From: "b@example.com", SMTPHost: "127.0.0.1", SMTPPort: addr.Port}}
	start := time.Now()
	if err := n.SendTest(context.Background()); err == nil {
		t.Fatal("a silent server must be an error")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v, want about the 300ms timeout", d)
	}
}
