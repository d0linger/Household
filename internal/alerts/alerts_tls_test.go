package alerts

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// testCertificate is a self-signed certificate made at run time for host.
func testCertificate(t *testing.T, host string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, roots
}

// smtpRecord is what the fake mail server saw.
type smtpRecord struct {
	commands   []string
	authOnTLS  bool
	message    string
	err        error
	tlsStarted bool
}

// fakeSMTP plays a minimal mail server on conn: implicit TLS or STARTTLS,
// AUTH PLAIN, one message and the given reply to QUIT.
func fakeSMTP(conn net.Conn, certificate tls.Certificate, implicit bool, quit string, done chan<- smtpRecord) {
	var record smtpRecord
	defer func() { _ = conn.Close(); done <- record }()
	config := &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12}
	secure := implicit
	if implicit {
		conn = tls.Server(conn, config)
	}
	text := textproto.NewConn(conn)
	reply := func(lines ...string) {
		for _, line := range lines {
			if record.err == nil {
				record.err = text.PrintfLine("%s", line)
			}
		}
	}
	reply("220 mail.example.org ESMTP")
	for record.err == nil {
		line, err := text.ReadLine()
		if err != nil {
			record.err = err
			return
		}
		verb := strings.ToUpper(strings.Fields(line + " ")[0])
		record.commands = append(record.commands, verb)
		switch verb {
		case "EHLO":
			if secure {
				reply("250-mail.example.org", "250 AUTH PLAIN")
			} else {
				reply("250-mail.example.org", "250 STARTTLS")
			}
		case "STARTTLS":
			reply("220 ready")
			server := tls.Server(conn, config)
			if record.err = server.Handshake(); record.err != nil {
				return
			}
			conn, text, secure, record.tlsStarted = server, textproto.NewConn(server), true, true
		case "AUTH":
			record.authOnTLS = secure
			reply("235 accepted")
		case "MAIL", "RCPT":
			reply("250 ok")
		case "DATA":
			reply("354 go ahead")
			lines, err := text.ReadDotLines()
			if err != nil {
				record.err = err
				return
			}
			record.message = strings.Join(lines, "\n")
			reply("250 queued")
		case "QUIT":
			reply(quit)
			return
		default:
			reply("502 unknown command")
		}
	}
}

// smtpSender sends to address, which dials a loopback listener that serves
// one connection with serve.
func smtpSender(t *testing.T, address string, roots *x509.CertPool, serve func(net.Conn)) *Sender {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		if conn, err := listener.Accept(); err == nil {
			serve(conn)
		}
	}()
	sender := NewSender(Config{SMTPAddress: address, SMTPUser: "household", SMTPPassword: "app password",
		SMTPFrom: "Household <household@example.org>", SMTPTo: []string{"me@example.org"}, Installation: "Zuhause"})
	sender.roots = roots
	sender.dial = func(ctx context.Context, network, target string) (net.Conn, error) {
		if network != "tcp" || target != address {
			t.Errorf("unexpected dial %q %q", network, target)
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
	}
	return sender
}

func TestMailUsesVerifiedTLS(t *testing.T) {
	certificate, roots := testCertificate(t, "mail.example.org")
	for _, tc := range []struct {
		name     string
		port     string
		implicit bool
	}{{"implicit TLS", "465", true}, {"STARTTLS", "587", false}} {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan smtpRecord, 1)
			sender := smtpSender(t, "mail.example.org:"+tc.port, roots, func(conn net.Conn) {
				fakeSMTP(conn, certificate, tc.implicit, "221 bye", done)
			})
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := sender.Send(ctx, Message{Title: "Sicherung überfällig", Body: "Grund: wrong_password"}); err != nil {
				t.Fatal(err)
			}
			record := <-done
			if record.err != nil || !record.authOnTLS || record.tlsStarted == tc.implicit ||
				!strings.Contains(record.message, "Grund: wrong_password") || record.commands[len(record.commands)-1] != "QUIT" {
				t.Fatalf("session %+v", record)
			}
		})
	}
	t.Run("certificate for another host", func(t *testing.T) {
		other, _ := testCertificate(t, "other.example.org")
		done := make(chan smtpRecord, 1)
		sender := smtpSender(t, "mail.example.org:465", roots, func(conn net.Conn) {
			fakeSMTP(conn, other, true, "221 bye", done)
		})
		if err := sender.Send(context.Background(), Message{Title: "x", Body: "y"}); err == nil {
			t.Fatal("a certificate for another host was accepted")
		}
		if record := <-done; record.authOnTLS || record.message != "" {
			t.Fatalf("credentials or message sent without a verified server: %+v", record)
		}
	})
	t.Run("server without STARTTLS", func(t *testing.T) {
		sender := smtpSender(t, "mail.example.org:587", roots, func(conn net.Conn) {
			defer func() { _ = conn.Close() }()
			text := textproto.NewConn(conn)
			_ = text.PrintfLine("220 mail.example.org ESMTP")
			if _, err := text.ReadLine(); err == nil {
				_ = text.PrintfLine("250 mail.example.org")
			}
			_, _ = text.ReadLine()
		})
		if err := sender.Send(context.Background(), Message{Title: "x", Body: "y"}); err == nil || err.Error() != "mail server does not offer STARTTLS" {
			t.Fatalf("plain-text server: %v", err)
		}
	})
	t.Run("failed QUIT", func(t *testing.T) {
		done := make(chan smtpRecord, 1)
		sender := smtpSender(t, "mail.example.org:465", roots, func(conn net.Conn) {
			fakeSMTP(conn, certificate, true, "421 4.3.0 relay.example.org says: internal details", done)
		})
		err := sender.Send(context.Background(), Message{Title: "x", Body: "y"})
		<-done
		if err == nil || strings.Contains(err.Error(), "relay.example.org") {
			t.Fatalf("QUIT failure: %v, want a fixed message without the server's text", err)
		}
	})
}
