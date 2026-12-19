//go:build windows

package core

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"
)

// fakeSMTP is a minimal plain SMTP server on localhost that records the
// commands it gets and refuses the recipient "nobody@x.be".
func fakeSMTP(t *testing.T) (port int, commands func() []string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	got := make(chan string, 100)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				w := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
				w("220 fake ESMTP")
				inData := false
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					line = strings.TrimRight(line, "\r\n")
					if inData {
						if line == "." {
							inData = false
							w("250 queued")
						}
						continue
					}
					verb := strings.ToUpper(strings.SplitN(line, " ", 2)[0])
					got <- verb
					switch {
					case verb == "EHLO":
						w("250-fake\r\n250 8BITMIME")
					case verb == "RCPT" && strings.Contains(line, "nobody@x.be"):
						w("550 no such user")
					case verb == "DATA":
						inData = true
						w("354 go ahead")
					case verb == "QUIT":
						w("221 bye")
						return
					default:
						w("250 ok")
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, func() []string {
		time.Sleep(100 * time.Millisecond)
		var out []string
		for {
			select {
			case v := <-got:
				out = append(out, v)
			default:
				return out
			}
		}
	}
}

func TestMailConnectionTestSendsNothing(t *testing.T) {
	port, commands := fakeSMTP(t)
	s := mailServer{Host: "127.0.0.1", Port: port, Security: mailSecurityNone, From: "app@x.be"}

	steps, err := testMailConnection(s, []string{"a@x.be"})
	if err != nil {
		t.Fatalf("test failed: %v (%v)", err, steps)
	}
	joined := strings.Join(steps, " | ")
	for _, want := range []string{"Connected", "Not encrypted", "No login", "1 recipient(s) accepted", "No e-mail was sent"} {
		if !strings.Contains(joined, want) {
			t.Errorf("steps miss %q: %s", want, joined)
		}
	}
	cmds := strings.Join(commands(), " ")
	if strings.Contains(cmds, "DATA") || !strings.Contains(cmds, "RSET") {
		t.Errorf("commands = %s; want RSET and no DATA", cmds)
	}

	if _, err := testMailConnection(s, []string{"nobody@x.be"}); err == nil || !strings.Contains(err.Error(), "nobody@x.be refused") {
		t.Errorf("refused recipient: err = %v", err)
	}
}

func TestSendMailToFakeServer(t *testing.T) {
	port, commands := fakeSMTP(t)
	s := mailServer{Host: "127.0.0.1", Port: port, Security: mailSecurityNone, From: "App <app@x.be>"}
	if err := sendMail(s, []string{"a@x.be"}, "Hi", "Body", time.Now()); err != nil {
		t.Fatal(err)
	}
	if cmds := strings.Join(commands(), " "); !strings.Contains(cmds, "MAIL RCPT DATA") {
		t.Errorf("commands = %s", cmds)
	}
	// STARTTLS required but not offered: a clear error, no mail.
	s.Security = mailSecurityStartTLS
	if err := sendMail(s, []string{"a@x.be"}, "Hi", "Body", time.Now()); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("missing STARTTLS: err = %v", err)
	}
}
