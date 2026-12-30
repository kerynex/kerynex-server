package infra

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kerynex/kerynex-server/internal/config"
)

type SMTPEmailProvider struct {
	cfg       config.SMTPConfig
	tlsConfig *tls.Config
}

func mailbox(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && !strings.ContainsAny(s, "\r\n")
}

func NewSMTPEmailProvider(c config.SMTPConfig) (*SMTPEmailProvider, error) {
	if c.Security == "" {
		c.Security = "starttls"
	}
	if c.Port == 0 {
		c.Port = 587
		if c.Security == "tls" {
			c.Port = 465
		}
	}
	if c.Host == "" || c.Port < 1 || c.Port > 65535 || !mailbox(c.From) ||
		(c.Security != "tls" && c.Security != "starttls") || (c.Username == "") != (c.Password == "") {
		return nil, errors.New("invalid SMTP host, port, sender, credentials or TLS mode")
	}
	return &SMTPEmailProvider{c, &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}}, nil
}

func (p *SMTPEmailProvider) SendEmail(ctx context.Context, to, subject, html string) error {
	if !mailbox(to) || strings.ContainsAny(subject, "\r\n") {
		return errors.New("invalid mail headers")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c := p.cfg
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port)))
	if err != nil {
		return errors.New("SMTP connection failed")
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err = conn.SetDeadline(deadline); err != nil {
		return err
	}
	transport := conn
	if c.Security == "tls" {
		transport = tls.Client(conn, p.tlsConfig)
	}
	client, err := smtp.NewClient(transport, c.Host)
	if err != nil {
		return errors.New("SMTP handshake failed")
	}
	defer func() { _ = client.Close() }()
	if c.Security == "starttls" {
		if err = client.StartTLS(p.tlsConfig); err != nil {
			return errors.New("SMTP STARTTLS failed")
		}
	}
	if c.Username != "" {
		_, methods := client.Extension("AUTH")
		supported := strings.Fields(strings.ToUpper(methods))
		auth := smtp.PlainAuth("", c.Username, c.Password, c.Host)
		if !slices.Contains(supported, "PLAIN") && slices.Contains(supported, "LOGIN") {
			auth = &loginAuth{cfg: c}
		}
		if err = client.Auth(auth); err != nil {
			return errors.New("SMTP authentication failed")
		}
	}
	if client.Mail(c.From) != nil || client.Rcpt(to) != nil {
		return errors.New("SMTP envelope rejected")
	}
	w, err := client.Data()
	if err != nil {
		return errors.New("SMTP data rejected")
	}
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nDate: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n", c.From, to, time.Now().Format(time.RFC1123Z), mime.BEncoding.Encode("UTF-8", subject))
	body := base64.StdEncoding.EncodeToString([]byte(html))
	for len(body) > 76 {
		msg += body[:76] + "\r\n"
		body = body[76:]
	}
	if _, err = fmt.Fprint(w, msg, body, "\r\n"); err != nil || w.Close() != nil {
		return errors.New("SMTP delivery failed")
	}
	_ = client.Quit()
	return nil
}

// Some SMTP relays only advertise LOGIN. Never send credentials before TLS.
type loginAuth struct {
	cfg  config.SMTPConfig
	step int
}

func (a *loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS || server.Name != a.cfg.Host {
		return "", nil, errors.New("untrusted SMTP connection")
	}
	return "LOGIN", nil, nil
}
func (a *loginAuth) Next(_ []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	switch a.step {
	case 1:
		return []byte(a.cfg.Username), nil
	case 2:
		return []byte(a.cfg.Password), nil
	default:
		return nil, errors.New("unexpected SMTP challenge")
	}
}
