// Package email sends verification messages through an operator-configured SMTP server.
package email

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"os"
	"strings"
)

// Sender delivers plain-text emails over SMTP (STARTTLS when advertised).
type Sender struct {
	Addr     string
	From     string
	Username string
	Password string
	TLS      bool
}

// NewFromEnv creates a Sender from LINOA_SMTP_ADDR / LINOA_SMTP_FROM and optional
// LINOA_SMTP_USERNAME / LINOA_SMTP_PASSWORD. It returns nil when SMTP is not configured.
func NewFromEnv() (*Sender, error) {
	addr := strings.TrimSpace(os.Getenv("LINOA_SMTP_ADDR"))
	from := strings.TrimSpace(os.Getenv("LINOA_SMTP_FROM"))
	if addr == "" || from == "" {
		return nil, nil
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return nil, fmt.Errorf("email: LINOA_SMTP_ADDR must be host:port: %w", err)
	}
	if strings.ContainsAny(from, "\r\n") {
		return nil, errors.New("email: invalid LINOA_SMTP_FROM")
	}
	s := &Sender{
		Addr:     addr,
		From:     from,
		Username: os.Getenv("LINOA_SMTP_USERNAME"),
		Password: os.Getenv("LINOA_SMTP_PASSWORD"),
	}
	if v := strings.TrimSpace(os.Getenv("LINOA_SMTP_TLS")); v == "1" || strings.EqualFold(v, "true") {
		s.TLS = true
	}
	return s, nil
}

func sanitizeHeader(v string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(v)
}

// Send delivers a plain-text message to one recipient.
func (s *Sender) Send(to, subject, body string) error {
	if s == nil {
		return errors.New("email: SMTP is not configured")
	}
	if strings.ContainsAny(to, "\r\n") || strings.ContainsAny(subject, "\r\n") {
		return errors.New("email: invalid header value")
	}
	host, _, err := net.SplitHostPort(s.Addr)
	if err != nil {
		host = s.Addr
	}
	var auth smtp.Auth
	if s.Username != "" {
		auth = smtp.PlainAuth("", s.Username, s.Password, host)
	}
	msg := "From: " + sanitizeHeader(s.From) + "\r\n" +
		"To: " + sanitizeHeader(to) + "\r\n" +
		"Subject: " + sanitizeHeader(subject) + "\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=UTF-8\r\n" +
		"\r\n" + body
	if s.TLS {
		return s.sendImplicitTLS(host, auth, to, []byte(msg))
	}
	return smtp.SendMail(s.Addr, auth, s.From, []string{to}, []byte(msg))
}

func (s *Sender) sendImplicitTLS(host string, auth smtp.Auth, to string, msg []byte) error {
	conn, err := tls.Dial("tcp", s.Addr, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	if err != nil {
		return err
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer c.Close()
	if auth != nil {
		if err := c.Auth(auth); err != nil {
			return err
		}
	}
	if err := c.Mail(s.From); err != nil {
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
	return c.Quit()
}
