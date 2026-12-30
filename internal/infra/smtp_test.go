package infra

import (
	"net/smtp"
	"testing"

	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/stretchr/testify/require"
)

func TestSMTPSecurity(t *testing.T) {
	c := config.SMTPConfig{Host: "smtp.example.org", From: "mail@example.org"}
	p, err := NewSMTPEmailProvider(c)
	require.NoError(t, err)
	require.Equal(t, 587, p.cfg.Port)
	require.Error(t, p.SendEmail(t.Context(), "bad\r\nBcc: a@example.org", "subject", "body"))
	require.Error(t, p.SendEmail(t.Context(), "a@example.org", "bad\r\nBcc: a@example.org", "body"))
	c.Security = "tls"
	p, err = NewSMTPEmailProvider(c)
	require.NoError(t, err)
	require.Equal(t, 465, p.cfg.Port)
	c.Security = "plain"
	_, err = NewSMTPEmailProvider(c)
	require.Error(t, err)
	auth := loginAuth{cfg: c}
	_, _, err = auth.Start(&smtp.ServerInfo{Name: c.Host})
	require.Error(t, err)
	_, _, err = auth.Start(&smtp.ServerInfo{Name: c.Host, TLS: true})
	require.NoError(t, err)
}
