package daemon

import (
	"fmt"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"
)

// A second email test while one is in flight is refused with 409, not sent.
func TestEmailTestRefusesAConcurrentSecond(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	accepted := make(chan struct{}, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
			accepted <- struct{}{} // held open, never greeted
		}
	}()
	release := func() {
		ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			c.Close()
		}
	}
	defer release()

	harness := fmt.Sprintf("integrations:\n  email:\n    to: you@example.com\n    from: idea@example.com\n    smtp_host: 127.0.0.1\n    smtp_port: %d\n", ln.Addr().(*net.TCPAddr).Port)
	_, ts, token, projectID := newIntegrationServer(t, harness, "", nil)
	url := ts.URL + "/api/v1/projects/" + projectID + "/integrations/email/test"

	first := make(chan int, 1)
	go func() {
		resp := doReq(t, http.MethodPost, url, token, "", "")
		resp.Body.Close()
		first <- resp.StatusCode
	}()
	select {
	case <-accepted:
	case <-time.After(10 * time.Second):
		t.Fatal("the first test never reached the SMTP server")
	}
	resp := doReq(t, http.MethodPost, url, token, "", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("second concurrent test = %d, want 409", resp.StatusCode)
	}
	release() // the first now fails fast instead of waiting out its timeout
	select {
	case <-first:
	case <-time.After(10 * time.Second):
		t.Fatal("the first test did not finish after its connection closed")
	}
}
