package email

import (
	"mime"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/integrations"
)

// An initiative title with CR/LF must not add headers to the mail (UX pass
// 2026-12, F5: "Habit\r\nBcc: injected@example.com" became a real Bcc).
func TestSubjectCannotInjectHeaders(t *testing.T) {
	n := &Notifier{Cfg: config.EmailConfig{To: "me@example.com", From: "idea@example.com"}}
	ev := integrations.Event{Kind: "initiative.created", InitiativeTitle: "Habit\r\nBcc: injected@example.com\nReply-To: x@evil"}
	msg := string(n.message(headline(ev), "body"))
	head, _, _ := strings.Cut(msg, "\r\n\r\n")
	lines := strings.Split(head, "\r\n")
	if len(lines) != 5 {
		t.Fatalf("header has %d lines, want 5:\n%s", len(lines), head)
	}
	for _, l := range lines {
		if strings.HasPrefix(l, "Bcc:") || strings.HasPrefix(l, "Reply-To:") || strings.ContainsAny(l, "\r\n") {
			t.Errorf("injected header line %q", l)
		}
	}
	// The subject is RFC 2047 encoded (it carries an em dash) and decodes to
	// the title on one line.
	subj := strings.TrimPrefix(lines[2], "Subject: ")
	dec, err := new(mime.WordDecoder).DecodeHeader(subj)
	if err != nil || !strings.Contains(dec, "Habit  Bcc: injected@example.com Reply-To: x@evil") || !strings.Contains(dec, "—") {
		t.Errorf("subject %q decodes to %q (%v)", subj, dec, err)
	}
}
