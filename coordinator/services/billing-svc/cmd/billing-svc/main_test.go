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

func TestMails(t *testing.T) {
	good := mail.Config{Host: "mail.example.org", Port: 587, From: "no-reply@example.org"}
	for name, c := range map[string]struct {
		cfg    config.Config
		says   string // in the one line of the log; empty: there is a mail and no line
		owners bool   // the owners of the Macs get theirs
	}{
		"complete":     {config.Config{AlarmMailTo: "op@example.org", SMTP: good}, "", true},
		"with a name":  {config.Config{AlarmMailTo: "Operators <op@example.org>", SMTP: good}, "", true},
		"nobody named": {config.Config{SMTP: good}, "IOGRID_ALARM_MAIL_TO", true},
		"no address":   {config.Config{AlarmMailTo: "op@example.org, x", SMTP: good}, "IOGRID_ALARM_MAIL_TO", true},
		"no server":    {config.Config{AlarmMailTo: "op@example.org"}, "host required", false},
		"a wrong port": {config.Config{AlarmMailTo: "op@example.org", SMTP: good, SMTPError: errors.New("SMTP_PORT is not a port")}, "SMTP_PORT", false},
	} {
		var log bytes.Buffer
		send, owners := mails(&c.cfg, slog.New(slog.NewTextHandler(&log, nil)))
		if (owners != nil) != c.owners {
			t.Errorf("%s: mails to the owners: %v", name, owners != nil)
		}
		lines := strings.Count(log.String(), "\n")
		if (send != nil) != (c.says == "") || (c.says == "") != (lines == 0) || lines > 1 || !strings.Contains(log.String(), c.says) {
			t.Errorf("%s: sends mails: %v, log: %s", name, send != nil, log.String())
		}
	}
}
