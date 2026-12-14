// Package email is the outbound email notifier: a bus Subscriber that sends
// each wanted domain event as a plain-text message over SMTP. Notifications
// only — email is never a capture channel.
package email

import (
	"context"
	"crypto/tls"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"strings"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/integrations"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// SubscriberName keys email's outbox rows and cursor.
const SubscriberName = "email"

// Notifier delivers events over SMTP.
type Notifier struct {
	Cfg config.EmailConfig
	// Password is the resolved SMTP password (empty for no auth).
	Password string
	// UIBase is the deep-link root; empty disables links.
	UIBase string
	// Redact scrubs known secrets from outbound text.
	Redact func(string) string

	wants map[integrations.Kind]bool
}

// Name implements integrations.Subscriber.
func (n *Notifier) Name() string { return SubscriberName }

// Wants implements integrations.Subscriber.
func (n *Notifier) Wants(ev integrations.Event) bool {
	if n.wants == nil {
		n.wants = map[integrations.Kind]bool{}
		for _, k := range n.Cfg.EffectiveEvents() {
			n.wants[integrations.Kind(k)] = true
		}
	}
	return n.wants[ev.Kind]
}

// Deliver implements integrations.Subscriber.
func (n *Notifier) Deliver(ctx context.Context, ev integrations.Event) error {
	if n.Redact != nil {
		ev.InitiativeTitle = n.Redact(ev.InitiativeTitle)
		ev.Reason = n.Redact(ev.Reason)
		ev.TaskTitle = n.Redact(ev.TaskTitle)
		ev.Summary = n.Redact(ev.Summary)
	}
	return n.send(ctx, headline(ev), body(ev, n.uiURL(ev)))
}

func (n *Notifier) uiURL(ev integrations.Event) string {
	if n.UIBase == "" || ev.InitiativeID == "" {
		return ""
	}
	return strings.TrimRight(n.UIBase, "/") + "/#/i/" + ev.InitiativeID
}

// SendTest sends one message through the configured SMTP server, the check
// behind POST .../integrations/email/test. It reports the server's refusal.
func (n *Notifier) SendTest(ctx context.Context) error {
	return n.send(ctx, "idea-harness: test message", "This is a test message from idea-harness. If you can read it, email notifications are set up.")
}

// sendTimeout bounds one whole SMTP conversation (dial, TLS, auth, data). A
// server that accepts the connection and then says nothing used to hold the
// caller until the OS gave up: smtp.SendMail has no deadline.
var sendTimeout = 30 * time.Second

// send is smtp.SendMail with a deadline: the same STARTTLS-when-offered, auth
// and envelope, on a connection that is dialed with ctx and cut off at
// sendTimeout.
func (n *Notifier) send(ctx context.Context, subject, text string) error {
	addr := net.JoinHostPort(n.Cfg.SMTPHost, fmt.Sprint(n.Cfg.EffectivePort()))
	dctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(dctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := dctx.Deadline()
	_ = conn.SetDeadline(deadline)
	c, err := smtp.NewClient(conn, n.Cfg.SMTPHost)
	if err != nil {
		return err
	}
	defer c.Close()
	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: n.Cfg.SMTPHost}); err != nil {
			return err
		}
	}
	if n.Cfg.SMTPUser != "" {
		if err := c.Auth(smtp.PlainAuth("", n.Cfg.SMTPUser, n.Password, n.Cfg.SMTPHost)); err != nil {
			return err
		}
	}
	if err := c.Mail(n.Cfg.From); err != nil {
		return err
	}
	if err := c.Rcpt(n.Cfg.To); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(n.message(subject, text)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// message is the RFC 5322 message send hands to SMTP.
func (n *Notifier) message(subject, text string) []byte {
	return []byte(
		"To: " + headerValue(n.Cfg.To) + "\r\n" +
			"From: " + headerValue(n.Cfg.From) + "\r\n" +
			"Subject: " + encodeSubject(subject) + "\r\n" +
			"MIME-Version: 1.0\r\n" +
			"Content-Type: text/plain; charset=utf-8\r\n" +
			"\r\n" +
			text)
}

// headerValue makes a value safe for one header line. The subject carries an
// initiative's title, which anyone who can create an initiative controls (a
// capture token, Telegram, Slack `/idea new`, a Linear issue): a CR or LF in it
// used to end the Subject line and add headers of the sender's choosing (Bcc,
// Reply-To, Content-Type). Every CR, LF and other control character becomes a
// space.
func headerValue(v string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, v)
}

// encodeSubject is headerValue plus RFC 2047 encoding when the subject is not
// plain ASCII (it always carries an em dash), so mail clients show it intact.
func encodeSubject(v string) string {
	v = headerValue(v)
	for _, r := range v {
		if r > 0x7e {
			return mime.QEncoding.Encode("utf-8", v)
		}
	}
	return v
}

// headline is a one-line subject for an event.
func headline(ev integrations.Event) string {
	name := ev.InitiativeTitle
	if name == "" {
		name = ev.ChangeSetRef
	}
	if name == "" {
		name = "idea-harness"
	}
	// Capped: the title is free text, and an encoded subject is never folded,
	// so a long one would run past a mail line's length limit.
	return fmt.Sprintf("idea-harness: %s — %s", humanKind(ev.Kind), domain.TrimToWordBoundary(name, 80))
}

func body(ev integrations.Event, url string) string {
	var b strings.Builder
	b.WriteString(humanKind(ev.Kind))
	if ev.InitiativeTitle != "" {
		b.WriteString("\nInitiative: " + ev.InitiativeTitle)
	}
	if ev.ChangeSetRef != "" {
		b.WriteString("\nChange set: " + ev.ChangeSetRef)
	}
	if ev.Reason != "" {
		// The reason code ("prd_gate") is a machine word; say it in words.
		reason := ev.Reason
		if ev.Kind == integrations.KindNeedsJudgment {
			reason = integrations.JudgmentReasonText(reason)
		}
		b.WriteString("\nReason: " + reason)
	}
	if ev.Summary != "" {
		b.WriteString("\nRun report: " + ev.Summary)
	}
	if ev.InboxCount > 0 {
		fmt.Fprintf(&b, "\nWaiting for you: %d item(s); run `idea inbox`", ev.InboxCount)
	}
	if url != "" {
		b.WriteString("\nOpen: " + url)
	}
	return b.String()
}

func humanKind(k integrations.Kind) string {
	switch k {
	case integrations.KindNeedsJudgment:
		return "Needs your judgment"
	case integrations.KindChangeSetReady:
		return "Change set ready for review"
	case integrations.KindVerifyFailed:
		return "Verification failed"
	case integrations.KindOutcomeDrifted:
		return "Outcome metric drifted"
	case integrations.KindAutopilotReady, integrations.KindAutopilotEscalated, integrations.KindAutopilotPaused,
		integrations.KindAutopilotCapHit, integrations.KindAutopilotNoProgress:
		return integrations.AutopilotHeadline(k)
	default:
		return strings.ReplaceAll(strings.ReplaceAll(string(k), "_", " "), ".", " ")
	}
}
