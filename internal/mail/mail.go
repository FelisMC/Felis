// Package mail delivers one-time codes and notices through an SMTP relay.
package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"felis.lolicon.best/internal/randid"
)

// SendTimeout bounds the whole SMTP conversation when the caller has no deadline.
const SendTimeout = 30 * time.Second

var (
	// ErrRecipientRefused reports that the relay answered and did not accept the recipient.
	ErrRecipientRefused = errors.New("recipient refused")
	// ErrMessageFailed reports any other failure after the relay accepted the sender.
	ErrMessageFailed = errors.New("message not accepted")
)

var mailAddress = regexp.MustCompile(`[^\s<>()"',;:]+@[^\s<>()"',;:]+`)

// Password contains the resolved secret, not its configuration reference.
type SMTP struct {
	Host     string
	Port     int
	From     string
	Username string
	Password string
	// RequireTLS rejects non-465 relays without STARTTLS and relays whose certificate does not verify.
	RequireTLS bool
	// Control validates the resolved relay address before connecting.
	Control func(network, address string, c syscall.RawConn) error
}

func (s *SMTP) SendOTP(ctx context.Context, email, code string) error {
	return s.send(ctx, email, message(s.From, email, code, time.Now()))
}

// SendNotice normalizes body line endings to CRLF.
func (s *SMTP) SendNotice(ctx context.Context, email, subject, body string) error {
	return s.send(ctx, email, notice(s.From, email, subject, body, time.Now()))
}

// Ping sends a self-test to From; success does not prove permission to send to external recipients.
func (s *SMTP) Ping(ctx context.Context) error {
	return s.send(ctx, s.From, selfTest(s.From, time.Now()))
}

func (s *SMTP) send(ctx context.Context, to string, msg []byte) error {
	c, err := s.connect(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := s.deliver(c, to, msg); err != nil {
		return err
	}
	// The relay has taken the message by now, whatever it answers to QUIT.
	_ = c.Quit()
	return nil
}

func (s *SMTP) deliver(c *smtp.Client, to string, msg []byte) error {
	if err := c.Mail(s.From); err != nil {
		return fmt.Errorf("smtp: MAIL FROM %s: %w", s.From, err)
	}
	if err := c.Rcpt(to); err != nil {
		if answer := relayAnswer(err); answer != nil {
			return fmt.Errorf("smtp: RCPT TO: %w: %w", ErrRecipientRefused, answer)
		}
		return fmt.Errorf("smtp: RCPT TO: %w: %w", ErrMessageFailed, err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp: DATA: %w: %w", ErrMessageFailed, withoutAddresses(err))
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("smtp: write message: %w: %w", ErrMessageFailed, err)
	}
	// Relays may reject the sender at end-of-DATA; include From in the error.
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp: relay refused mail from %s: %w: %w", s.From, ErrMessageFailed, withoutAddresses(err))
	}
	return nil
}

// relayAnswer returns the relay's reply with e-mail addresses blanked, or nil when err is not a reply.
func relayAnswer(err error) *textproto.Error {
	var answer *textproto.Error
	if !errors.As(err, &answer) {
		return nil
	}
	return &textproto.Error{Code: answer.Code, Msg: mailAddress.ReplaceAllString(answer.Msg, "[address]")}
}

func withoutAddresses(err error) error {
	if answer := relayAnswer(err); answer != nil {
		return answer
	}
	return err
}

// connect uses implicit TLS on 465, STARTTLS otherwise, with one deadline for the entire conversation.
func (s *SMTP) connect(ctx context.Context) (*smtp.Client, error) {
	addr := net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(SendTimeout)
	}
	dialer := &net.Dialer{Deadline: deadline, Control: s.Control}
	// Without RequireTLS the relay sits on a trusted link, so its self-signed certificate is accepted.
	tlsConfig := &tls.Config{ServerName: s.Host, InsecureSkipVerify: !s.RequireTLS}

	var conn net.Conn
	var err error
	if s.Port == 465 {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tlsConfig}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, fmt.Errorf("smtp: dial %s: %w", addr, err)
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("smtp: set deadline: %w", err)
	}

	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("smtp: handshake %s: %w", addr, err)
	}
	if s.Port != 465 {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsConfig); err != nil {
				c.Close()
				return nil, fmt.Errorf("smtp: starttls: %w", err)
			}
		} else if s.RequireTLS {
			c.Close()
			return nil, fmt.Errorf("smtp: %s does not offer STARTTLS, so mail to it would cross the network unencrypted; "+
				"use port 465 or a relay with STARTTLS, or set [smtp] require_tls = false for a relay you reach over a trusted link", addr)
		}
	}
	if s.Username != "" {
		// PlainAuth independently rejects credentials on an unencrypted connection.
		if err := c.Auth(smtp.PlainAuth("", s.Username, s.Password, s.Host)); err != nil {
			c.Close()
			return nil, fmt.Errorf("smtp: auth as %s: %w", s.Username, err)
		}
	}
	return c, nil
}

// headers uses CRLF, Q-encodes non-ASCII subjects and folds them between encoded words.
func headers(from, to, subject string, now time.Time) string {
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + to + "\r\n")
	b.WriteString("Subject: " + strings.ReplaceAll(mime.QEncoding.Encode("utf-8", subject), "?= =?", "?=\r\n =?") + "\r\n")
	b.WriteString("Date: " + now.Format(time.RFC1123Z) + "\r\n")
	b.WriteString("Message-ID: " + newMessageID(from) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n")
	b.WriteString("\r\n")
	return b.String()
}

// newMessageID names each mail, because some relays add no ID and large providers refuse mail without one.
func newMessageID(from string) string {
	domain := strings.TrimRight(from[strings.LastIndexByte(from, '@')+1:], "> ")
	return "<" + randid.Hex(16) + "@" + domain + ">"
}

func message(from, to, code string, now time.Time) []byte {
	var b strings.Builder
	b.WriteString(headers(from, to, "Felis 验证码 · verification code", now))
	b.WriteString("Your Felis verification code / Felis 验证码:\r\n")
	b.WriteString("\r\n")
	b.WriteString("    " + code + "\r\n")
	b.WriteString("\r\n")
	b.WriteString("The code is valid for 10 minutes. / 验证码 10 分钟内有效。\r\n")
	b.WriteString("If you didn't request this, ignore this message. / 若非本人操作，请忽略此邮件。\r\n")
	return []byte(b.String())
}

func selfTest(from string, now time.Time) []byte {
	var b strings.Builder
	b.WriteString(headers(from, from, "Felis 邮件设置测试 · mail settings test", now))
	b.WriteString("Felis 已通过此邮件服务器发出本测试邮件，邮件设置可以正常使用。\r\n")
	b.WriteString("Felis sent this test message through this mail server, so the mail settings work.\r\n")
	b.WriteString("\r\n")
	b.WriteString("本邮件在保存邮件设置时自动发送，无需回复。 / Sent automatically when the mail settings were saved; no reply is needed.\r\n")
	return []byte(b.String())
}

func notice(from, to, subject, body string, now time.Time) []byte {
	body = strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n")
	if !strings.HasSuffix(body, "\r\n") {
		body += "\r\n"
	}
	return []byte(headers(from, to, subject, now) + body)
}
