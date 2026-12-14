package daemon

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// smtpStub accepts one message and records it.
func smtpStub(t *testing.T) (host string, port int, got func() string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var mu sync.Mutex
	var data strings.Builder
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				rd := bufio.NewReader(conn)
				fmt.Fprint(conn, "220 stub\r\n")
				inData := false
				for {
					line, err := rd.ReadString('\n')
					if err != nil {
						return
					}
					if inData {
						if line == ".\r\n" {
							inData = false
							fmt.Fprint(conn, "250 ok\r\n")
							continue
						}
						mu.Lock()
						data.WriteString(line)
						mu.Unlock()
						continue
					}
					switch cmd := strings.ToUpper(strings.TrimSpace(line)); {
					case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
						fmt.Fprint(conn, "250 stub\r\n")
					case cmd == "DATA":
						inData = true
						fmt.Fprint(conn, "354 go\r\n")
					case cmd == "QUIT":
						fmt.Fprint(conn, "221 bye\r\n")
						return
					default:
						fmt.Fprint(conn, "250 ok\r\n")
					}
				}
			}()
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", addr.Port, func() string {
		mu.Lock()
		defer mu.Unlock()
		return data.String()
	}
}

// POST .../integrations/email/test used to answer 404 "use slack or linear"
// although PUT accepts email; it sends one real message and reports the result.
func TestIntegrationTestEmailAndTelegram(t *testing.T) {
	host, port, got := smtpStub(t)
	harness := fmt.Sprintf("integrations:\n  email:\n    to: you@example.com\n    from: idea@example.com\n    smtp_host: %s\n    smtp_port: %d\n", host, port)
	_, ts, token, projectID := newIntegrationServer(t, harness, "", nil)
	base := ts.URL + "/api/v1/projects/" + projectID + "/integrations/"

	resp := doReq(t, http.MethodPost, base+"email/test", token, "", "")
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || out["ok"] != true {
		t.Fatalf("email test = %d %v", resp.StatusCode, out)
	}
	if msg := got(); !strings.Contains(msg, "To: you@example.com") || !strings.Contains(msg, "test message") {
		t.Fatalf("the stub received %q", msg)
	}

	// Telegram has nothing to send to: a clear 400, not a 404 contradicting PUT.
	resp = doReq(t, http.MethodPost, base+"telegram/test", token, "", "")
	var terr map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&terr)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(terr["error"], "no connection test") {
		t.Fatalf("telegram test = %d %v", resp.StatusCode, terr)
	}
}
