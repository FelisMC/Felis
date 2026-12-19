package mail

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

func TestRelayCertificateIsVerifiedOnlyWhenTLSIsRequired(t *testing.T) {
	for _, required := range []bool{true, false} {
		port, delivered := selfSignedRelay(t)
		s := &SMTP{Host: "127.0.0.1", Port: port, From: "felis@example.test", RequireTLS: required}
		err := s.Ping(context.Background())
		msg := <-delivered
		if required {
			if err == nil || !strings.Contains(err.Error(), "starttls") || msg != "" {
				t.Fatalf("TLS required: err = %v, delivered %q; want a STARTTLS refusal and no mail", err, msg)
			}
			continue
		}
		if err != nil || !strings.Contains(msg, "Felis sent this test message") {
			t.Fatalf("TLS not required: err = %v, delivered %q; want the test mail over the self-signed connection", err, msg)
		}
	}
}

// selfSignedRelay answers one SMTP conversation that offers STARTTLS with a self-signed certificate and reports the message it queued.
func selfSignedRelay(t *testing.T) (int, <-chan string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "relay"},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:   time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	delivered := make(chan string, 1)
	go func() {
		var msg string
		defer func() { delivered <- msg }()
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		conn.SetDeadline(time.Now().Add(10 * time.Second))
		defer func() { conn.Close() }()
		tp, secure := textproto.NewConn(conn), false
		tp.PrintfLine("220 relay")
		for {
			line, err := tp.ReadLine()
			if err != nil {
				return
			}
			switch verb, _, _ := strings.Cut(strings.ToUpper(line), " "); verb {
			case "EHLO":
				if secure {
					tp.PrintfLine("250 relay")
				} else {
					tp.PrintfLine("250-relay\r\n250 STARTTLS")
				}
			case "STARTTLS":
				tp.PrintfLine("220 ready")
				conn = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}})
				tp, secure = textproto.NewConn(conn), true
			case "DATA":
				tp.PrintfLine("354 go ahead")
				lines, err := tp.ReadDotLines()
				if err != nil {
					return
				}
				msg = strings.Join(lines, "\n")
				tp.PrintfLine("250 queued")
			case "QUIT":
				tp.PrintfLine("221 bye")
				return
			default:
				tp.PrintfLine("250 ok")
			}
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, delivered
}
