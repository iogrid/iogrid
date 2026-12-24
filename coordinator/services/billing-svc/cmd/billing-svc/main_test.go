package main

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/config"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
)

func TestAlarmMail(t *testing.T) {
	good := mail.Config{Host: "mail.example.org", Port: 587, From: "no-reply@example.org"}
	for name, c := range map[string]struct {
		cfg  config.Config
		says string // in the one line of the log; empty: there is a mail and no line
	}{
		"complete":     {config.Config{AlarmMailTo: "op@example.org", SMTP: good}, ""},
		"with a name":  {config.Config{AlarmMailTo: "Operators <op@example.org>", SMTP: good}, ""},
		"nobody named": {config.Config{SMTP: good}, "IOGRID_ALARM_MAIL_TO"},
		"no address":   {config.Config{AlarmMailTo: "op@example.org, x", SMTP: good}, "IOGRID_ALARM_MAIL_TO"},
		"no server":    {config.Config{AlarmMailTo: "op@example.org"}, "host required"},
		"a wrong port": {config.Config{AlarmMailTo: "op@example.org", SMTP: good, SMTPError: errors.New("SMTP_PORT is not a port")}, "SMTP_PORT"},
	} {
		var log bytes.Buffer
		send := alarmMail(&c.cfg, slog.New(slog.NewTextHandler(&log, nil)))
		lines := strings.Count(log.String(), "\n")
		if (send != nil) != (c.says == "") || (c.says == "") != (lines == 0) || lines > 1 || !strings.Contains(log.String(), c.says) {
			t.Errorf("%s: sends mails: %v, log: %s", name, send != nil, log.String())
		}
	}
}
