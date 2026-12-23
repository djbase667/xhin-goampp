//go:build windows

package core

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"strconv"
	"strings"
	"time"
)

// Plain SMTP client for notifications: STARTTLS (587), SSL/TLS (465) or an
// unencrypted connection (25), with AUTH PLAIN or LOGIN. Nothing here is
// Windows-specific, so it can be tested against any SMTP server.

const (
	mailSecurityStartTLS = "starttls"
	mailSecurityTLS      = "tls"
	mailSecurityNone     = "none"
	mailTimeout          = 30 * time.Second
)

type mailServer struct {
	Host       string
	Port       int
	Security   string
	SkipVerify bool
	Username   string
	Password   string
	From       string
}

func defaultMailPort(security string) int {
	switch security {
	case mailSecurityTLS:
		return 465
	case mailSecurityNone:
		return 25
	default:
		return 587
	}
}

// parseRecipients splits "a@x.be, b@y.be; c@z.be" into checked addresses.
func parseRecipients(s string) ([]string, error) {
	var out []string
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		a, err := mail.ParseAddress(part)
		if err != nil {
			return nil, fmt.Errorf("%q is not a valid e-mail address", part)
		}
		out = append(out, a.Address)
	}
	return out, nil
}

// validateServer checks everything needed to connect and log in.
func (s mailServer) validateServer() error {
	switch {
	case strings.TrimSpace(s.Host) == "":
		return errors.New("enter the mail server")
	case s.Port <= 0 || s.Port > 65535:
		return errors.New("enter a valid port")
	case s.Security != mailSecurityStartTLS && s.Security != mailSecurityTLS && s.Security != mailSecurityNone:
		return fmt.Errorf("unknown security %q", s.Security)
	}
	if _, err := mail.ParseAddress(s.From); err != nil {
		return errors.New("enter a valid sender address")
	}
	return nil
}

func (s mailServer) validate(to []string) error {
	if err := s.validateServer(); err != nil {
		return err
	}
	if len(to) == 0 {
		return errors.New("enter at least one recipient")
	}
	return nil
}

// openMailSession connects, encrypts and logs in, reporting each step that
// succeeded. The caller closes the client.
func openMailSession(s mailServer, report func(string)) (*smtp.Client, error) {
	addr := net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	tlsConf := &tls.Config{ServerName: s.Host, InsecureSkipVerify: s.SkipVerify, MinVersion: tls.VersionTLS12}
	dialer := &net.Dialer{Timeout: mailTimeout}

	var conn net.Conn
	var err error
	if s.Security == mailSecurityTLS {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsConf)
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return nil, fmt.Errorf("connecting to %s: %w", addr, err)
	}
	report("Connected to " + addr)
	_ = conn.SetDeadline(time.Now().Add(2 * mailTimeout))
	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("mail server greeting: %w", err)
	}
	fail := func(err error) (*smtp.Client, error) {
		c.Close()
		return nil, err
	}

	if err := c.Hello(helloName()); err != nil {
		return fail(fmt.Errorf("EHLO: %w", err))
	}
	if s.Security == mailSecurityStartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fail(errors.New("the mail server does not offer STARTTLS; choose SSL/TLS or check the port"))
		}
		if err := c.StartTLS(tlsConf); err != nil {
			return fail(fmt.Errorf("STARTTLS: %w", err))
		}
	}
	if st, ok := c.TLSConnectionState(); ok {
		cert := "certificate checked"
		if s.SkipVerify {
			cert = "certificate NOT checked (self-signed allowed)"
		}
		report(fmt.Sprintf("Encrypted with %s, %s", tls.VersionName(st.Version), cert))
	} else {
		report("Not encrypted")
	}
	if s.Username == "" {
		report("No login (no user name entered)")
		return c, nil
	}
	ok, mechs := c.Extension("AUTH")
	if !ok {
		return fail(errors.New("the mail server does not accept a login on this connection"))
	}
	var auth smtp.Auth
	mech := ""
	switch upper := " " + strings.ToUpper(mechs) + " "; {
	case strings.Contains(upper, " PLAIN "):
		auth, mech = smtp.PlainAuth("", s.Username, s.Password, s.Host), "PLAIN"
	case strings.Contains(upper, " LOGIN "):
		auth, mech = &loginAuth{username: s.Username, password: s.Password, host: s.Host}, "LOGIN"
	default:
		return fail(fmt.Errorf("the mail server offers no supported login method (%s)", mechs))
	}
	if err := c.Auth(auth); err != nil {
		return fail(fmt.Errorf("login: %w", err))
	}
	report(fmt.Sprintf("Logged in as %s (%s)", s.Username, mech))
	return c, nil
}

// checkEnvelope announces the sender and the recipients.
func checkEnvelope(c *smtp.Client, from *mail.Address, to []string) error {
	if err := c.Mail(from.Address); err != nil {
		return fmt.Errorf("sender %s refused: %w", from.Address, err)
	}
	for _, rcpt := range to {
		if err := c.Rcpt(rcpt); err != nil {
			return fmt.Errorf("recipient %s refused: %w", rcpt, err)
		}
	}
	return nil
}

// sendMail delivers one plain-text message to every recipient.
func sendMail(s mailServer, to []string, subject, body string, now time.Time) error {
	if err := s.validate(to); err != nil {
		return err
	}
	c, err := openMailSession(s, func(string) {})
	if err != nil {
		return err
	}
	defer c.Close()
	from, _ := mail.ParseAddress(s.From) // checked by validate
	if err := checkEnvelope(c, from, to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("DATA: %w", err)
	}
	if _, err := w.Write(buildMailMessage(from.String(), to, subject, body, now)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("message refused: %w", err)
	}
	return c.Quit()
}

// testMailConnection runs everything sendMail does except sending: connect,
// encrypt, log in and have the sender and recipients accepted, then cancel.
// It returns the steps that succeeded, also when a later step fails.
func testMailConnection(s mailServer, to []string) ([]string, error) {
	var steps []string
	report := func(step string) { steps = append(steps, step) }
	if err := s.validateServer(); err != nil {
		return steps, err
	}
	c, err := openMailSession(s, report)
	if err != nil {
		return steps, err
	}
	defer c.Close()
	if len(to) > 0 {
		from, _ := mail.ParseAddress(s.From) // checked by validateServer
		if err := checkEnvelope(c, from, to); err != nil {
			return steps, err
		}
		report(fmt.Sprintf("Sender %s and %d recipient(s) accepted", from.Address, len(to)))
		if err := c.Reset(); err != nil {
			return steps, fmt.Errorf("RSET: %w", err)
		}
	}
	_ = c.Quit()
	report("No e-mail was sent")
	return steps, nil
}

func helloName() string {
	if h, err := os.Hostname(); err == nil && h != "" && !strings.ContainsAny(h, " \t") {
		return h
	}
	return "localhost"
}

// buildMailMessage renders an RFC 5322 message with a UTF-8,
// quoted-printable text body.
func buildMailMessage(from string, to []string, subject, body string, now time.Time) []byte {
	var b bytes.Buffer
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	domain := "localhost"
	if at := strings.LastIndex(from, "@"); at >= 0 {
		domain = strings.Trim(from[at+1:], "> ")
	}
	fmt.Fprintf(&b, "From: %s\r\n", from)
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(to, ", "))
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
	fmt.Fprintf(&b, "Date: %s\r\n", now.Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Message-ID: <%s@%s>\r\n", hex.EncodeToString(id), domain)
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("Content-Transfer-Encoding: quoted-printable\r\n")
	b.WriteString("X-Mailer: Xhin GoAmpp\r\n\r\n")
	qp := quotedprintable.NewWriter(&b)
	_, _ = qp.Write([]byte(strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n")))
	_ = qp.Close()
	b.WriteString("\r\n")
	return b.Bytes()
}

// loginAuth implements AUTH LOGIN, which some servers (Microsoft 365, older
// Exchange) offer instead of PLAIN. Like PLAIN it is refused without TLS,
// except to localhost.
type loginAuth struct {
	username, password, host string
	step                     int
}

func (a *loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS && !isLocalhost(server.Name) {
		return "", nil, errors.New("unencrypted connection: refusing to send the password")
	}
	if server.Name != a.host {
		return "", nil, errors.New("wrong host name")
	}
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	prompt := strings.ToLower(strings.TrimSpace(string(fromServer)))
	switch {
	case strings.HasPrefix(prompt, "user"):
		return []byte(a.username), nil
	case strings.HasPrefix(prompt, "pass"):
		return []byte(a.password), nil
	case a.step == 1:
		return []byte(a.username), nil
	case a.step == 2:
		return []byte(a.password), nil
	}
	return nil, fmt.Errorf("unexpected server prompt %q", fromServer)
}

func isLocalhost(h string) bool {
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}
