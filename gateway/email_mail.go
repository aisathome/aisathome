// The sign-in mail and its delivery: one plain multipart (text and HTML) message, no images,
// no tracking, sent over SMTP with STARTTLS required, from a queue after the HTTP answer. The
// same server sends the plain-text mails: ban notices (bannotice.go) and heartbeat incidents
// (campaigns_http.go).
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	texttemplate "text/template"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/heartbeat"
)

const (
	smtpDialTimeout = 10 * time.Second
	smtpTimeout     = 30 * time.Second // the whole conversation
)

// mailWorker sends queued sign-in mails one at a time until Close.
func (g *Gateway) mailWorker() {
	defer g.bg.Done()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-g.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	for {
		select {
		case <-g.stop:
			return
		case m := <-g.email.queue:
			if err := g.email.send(ctx, m); err != nil {
				g.log.Warn("email not sent", "address_check", m.connector != "", "err", redactSMTP(err, m.to))
				if m.check != "" {
					g.email.checks.undelivered(m.check, m.code) // the card says so, rather than wait for a code that never comes
				}
			}
		}
	}
}

// redactSMTP keeps the address out of the log: a server's reply may quote it.
func redactSMTP(err error, to string) string {
	var tp *textproto.Error
	if errors.As(err, &tp) {
		return fmt.Sprintf("SMTP reply %d", tp.Code)
	}
	s := strings.ReplaceAll(err.Error(), to, "<address>")
	return strings.ReplaceAll(s, strings.ToLower(to), "<address>")
}

// send delivers one mail. Without STARTTLS nothing is sent: the password and the code never
// cross the network in clear.
func (e *emailSignIn) send(ctx context.Context, m emailMsg) error {
	msg, err := e.message(m)
	if err != nil {
		return err
	}
	return e.deliver(ctx, m.to, msg)
}

// deliver sends one built message to one address (the sign-in mail, a ban notice: bannotice.go).
func (e *emailSignIn) deliver(ctx context.Context, to string, msg []byte) error {
	d := net.Dialer{Timeout: smtpDialTimeout}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(e.cfg.SMTPHost, strconv.Itoa(e.cfg.SMTPPort)))
	if err != nil {
		return err
	}
	conn.SetDeadline(time.Now().Add(smtpTimeout))
	stop := context.AfterFunc(ctx, func() { conn.Close() }) // shutdown interrupts a stalled server
	defer stop()
	c, err := smtp.NewClient(conn, e.cfg.SMTPHost)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if err := c.Hello(e.site); err != nil {
		return err
	}
	if ok, _ := c.Extension("STARTTLS"); !ok {
		return errors.New("SMTP server offers no STARTTLS; refusing to send")
	}
	if err := c.StartTLS(&tls.Config{ServerName: e.cfg.SMTPHost, RootCAs: e.cfg.RootCAs, MinVersion: tls.VersionTLS12}); err != nil {
		return err
	}
	if err := c.Auth(smtp.PlainAuth("", e.cfg.SMTPUser, e.cfg.SMTPPassword, e.cfg.SMTPHost)); err != nil {
		return err
	}
	if err := c.Mail(e.from.Address); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	c.Quit() // the server took the mail with its answer to the data: a QUIT that fails changes nothing
	return nil
}

// plainMessage builds a plain-text mail, no tracking (a ban notice, a heartbeat's mail). The subject
// is the caller's own text, never a client's: it must hold no line break.
func plainMessage(from *mail.Address, to, subject, text string, now time.Time) []byte {
	id := make([]byte, 16)
	rand.Read(id)
	domain := from.Address[strings.LastIndexByte(from.Address, '@')+1:]
	hdr := []string{
		"From: " + from.String(),
		"To: <" + to + ">",
		"Subject: " + strings.NewReplacer("\r", " ", "\n", " ").Replace(subject),
		"Date: " + now.UTC().Format(time.RFC1123Z),
		"Message-ID: <" + hex.EncodeToString(id) + "@" + domain + ">",
		"MIME-Version: 1.0",
		"Auto-Submitted: auto-generated",
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: quoted-printable",
	}
	var b bytes.Buffer
	b.WriteString(strings.Join(hdr, "\r\n") + "\r\n\r\n")
	qw := quotedprintable.NewWriter(&b)
	qw.Write([]byte(strings.ReplaceAll(text, "\n", "\r\n")))
	qw.Close()
	return b.Bytes()
}

// sendHeartbeat mails a heartbeat incident's event to its rule's address, from the sign-in mail's
// sender through its server (campaigns_http.go).
func (e *emailSignIn) sendHeartbeat(ctx context.Context, ev heartbeat.Event) error {
	subject, text := ev.Mail(e.site)
	return e.deliver(ctx, ev.Notify, plainMessage(e.from, ev.Notify, subject, text, time.Now()))
}

type mailBody struct {
	Site, Code, Link, At string
	Connector            string // an address check for this connector (emailMsg.connector)
}

// message builds the mail: the code in the subject and body, the link with its token in the
// fragment (so it never reaches a server or a log), and the time of the request.
func (e *emailSignIn) message(m emailMsg) ([]byte, error) {
	d := mailBody{Site: e.site, Code: m.code, Link: e.publicURL + "/account/email#t=" + m.token,
		At: m.at.UTC().Format("2006-01-02 15:04 UTC"), Connector: m.connector}
	tt, ht, subject := mailText, mailHTML, e.site+" sign-in code: "+m.code
	if m.connector != "" {
		tt, ht, subject = addrCheckText, addrCheckHTML, e.site+" code for your "+m.connector+" address: "+m.code
	}
	var text, html bytes.Buffer
	if err := tt.Execute(&text, d); err != nil {
		return nil, err
	}
	if err := ht.Execute(&html, d); err != nil {
		return nil, err
	}
	id := make([]byte, 16)
	rand.Read(id)
	domain := e.from.Address[strings.LastIndexByte(e.from.Address, '@')+1:]

	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	hdr := []string{
		"From: " + e.from.String(),
		"To: <" + m.to + ">",
		"Subject: " + subject,
		"Date: " + m.at.UTC().Format(time.RFC1123Z),
		"Message-ID: <" + hex.EncodeToString(id) + "@" + domain + ">",
		"MIME-Version: 1.0",
		"Auto-Submitted: auto-generated",
		`Content-Type: multipart/alternative; boundary="` + mw.Boundary() + `"`,
	}
	var out bytes.Buffer
	out.WriteString(strings.Join(hdr, "\r\n") + "\r\n\r\n")
	for _, p := range []struct {
		typ  string
		body []byte
	}{{"text/plain", text.Bytes()}, {"text/html", html.Bytes()}} {
		pw, err := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {p.typ + "; charset=utf-8"},
			"Content-Transfer-Encoding": {"quoted-printable"}})
		if err != nil {
			return nil, err
		}
		qw := quotedprintable.NewWriter(pw)
		qw.Write(p.body)
		qw.Close()
	}
	mw.Close()
	out.Write(b.Bytes())
	return out.Bytes(), nil
}

var mailText = texttemplate.Must(texttemplate.New("text").Parse(`Your sign-in code for {{.Site}}:

    {{.Code}}

Or open this link in the browser where you asked for the code:
{{.Link}}

Requested {{.At}}. The code and the link work once, for 10 minutes.

Only enter this code on {{.Site}}. If you didn't ask, ignore this email.
`))

// addrCheckText and addrCheckHTML are the mail that confirms an address for a connector ("Run on BOINC").
var addrCheckText = texttemplate.Must(texttemplate.New("check").Parse(`Your code to use this address for {{.Connector}} on {{.Site}}:

    {{.Code}}

Enter it on your account page, where you asked for it. It works once, for 10 minutes.
Requested {{.At}}.

Someone signed in to {{.Site}} asked to give this address to our {{.Connector}} project.
If it wasn't you, ignore this email: nothing happens without the code.
`))

var addrCheckHTML = template.Must(template.New("check").Parse(`<!doctype html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5">
<p>Your code to use this address for {{.Connector}} on {{.Site}}:</p>
<p style="font-size:1.6em;font-weight:bold;letter-spacing:.15em">{{.Code}}</p>
<p>Enter it on your account page, where you asked for it. It works once, for 10 minutes. Requested {{.At}}.</p>
<p>Someone signed in to {{.Site}} asked to give this address to our {{.Connector}} project.
If it wasn't you, ignore this email: nothing happens without the code.</p>
</body></html>
`))

var mailHTML = template.Must(template.New("html").Parse(`<!doctype html>
<html><body style="font-family:system-ui,sans-serif;line-height:1.5">
<p>Your sign-in code for {{.Site}}:</p>
<p style="font-size:1.6em;font-weight:bold;letter-spacing:.15em">{{.Code}}</p>
<p>Or <a href="{{.Link}}">continue signing in</a> in the browser where you asked for the code.</p>
<p>Requested {{.At}}. The code and the link work once, for 10 minutes.</p>
<p>Only enter this code on {{.Site}}. If you didn't ask, ignore this email.</p>
</body></html>
`))
