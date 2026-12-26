// Package mail holds the texts of the mails that identity-svc sends.
package mail

import (
	"bytes"
	"fmt"
	"html/template"
	textTemplate "text/template"
)

// LinkData is what the magic-link template needs.
type LinkData struct {
	URL          string
	ExpiresIn    string // human-readable, e.g. "10 minutes"
	Intent       string // signin | step_up | merge
	BrandName    string // "iogrid"
	SupportEmail string
}

const magicLinkHTML = `<!doctype html>
<html>
  <body style="font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',sans-serif;background:#f5f5f7;margin:0;padding:24px;color:#111;">
    <div style="max-width:480px;margin:0 auto;background:#fff;border-radius:12px;padding:32px;">
      <h1 style="margin:0 0 16px 0;font-size:22px;">Sign in to {{.BrandName}}</h1>
      {{if eq .Intent "step_up"}}
      <p>You just initiated a privileged operation (payout change, identity merge or account deletion). To continue, confirm it's really you by clicking the link below.</p>
      {{else if eq .Intent "merge"}}
      <p>You're about to merge this email into your existing {{.BrandName}} account. Click the link below to confirm.</p>
      {{else}}
      <p>Click the link below to sign in. The link expires in {{.ExpiresIn}}.</p>
      {{end}}
      <p style="margin:24px 0;">
        <a href="{{.URL}}" style="display:inline-block;padding:12px 18px;background:#111;color:#fff;border-radius:8px;text-decoration:none;font-weight:600;">Sign in to {{.BrandName}}</a>
      </p>
      <p style="font-size:13px;color:#666;">If you didn't request this, you can ignore this email — nothing will happen.</p>
      <p style="font-size:13px;color:#666;">Need help? <a href="mailto:{{.SupportEmail}}">{{.SupportEmail}}</a></p>
    </div>
  </body>
</html>`

const magicLinkText = `Sign in to {{.BrandName}}

{{if eq .Intent "step_up"}}You just initiated a privileged operation. To continue, open this link:
{{else if eq .Intent "merge"}}You're about to merge this email into your existing {{.BrandName}} account. Open this link to confirm:
{{else}}Click this link to sign in. It expires in {{.ExpiresIn}}.
{{end}}

  {{.URL}}

If you didn't request this, you can ignore this email — nothing will happen.
Need help? {{.SupportEmail}}
`

// RenderMagicLink renders the standard sign-in / step-up / merge email.
func RenderMagicLink(d LinkData) (subject, htmlBody, textBody string, err error) {
	if d.BrandName == "" {
		d.BrandName = "iogrid"
	}
	if d.SupportEmail == "" {
		d.SupportEmail = "support@iogrid.org"
	}
	var hb, tb bytes.Buffer
	if t, err := template.New("h").Parse(magicLinkHTML); err == nil {
		_ = t.Execute(&hb, d)
	} else {
		return "", "", "", err
	}
	if t, err := textTemplate.New("t").Parse(magicLinkText); err == nil {
		_ = t.Execute(&tb, d)
	} else {
		return "", "", "", err
	}
	switch d.Intent {
	case "step_up":
		subject = fmt.Sprintf("Confirm your %s action", d.BrandName)
	case "merge":
		subject = fmt.Sprintf("Confirm merging this email into your %s account", d.BrandName)
	default:
		subject = fmt.Sprintf("Your %s sign-in link", d.BrandName)
	}
	return subject, hb.String(), tb.String(), nil
}

// MergeNoticeData captures the values used in the "your account was
// merged" notification sent to both old + new email after auto-merge.
type MergeNoticeData struct {
	BrandName     string
	OtherEmail    string
	MatchedEmail  string
	PrimaryEmail  string
	SupportEmail  string
}

const mergeNoticeHTML = `<!doctype html>
<html>
  <body style="font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',sans-serif;background:#f5f5f7;margin:0;padding:24px;color:#111;">
    <div style="max-width:480px;margin:0 auto;background:#fff;border-radius:12px;padding:32px;">
      <h1 style="margin:0 0 16px 0;font-size:22px;">Your {{.BrandName}} accounts were merged</h1>
      <p>We detected that <strong>{{.MatchedEmail}}</strong> is a verified email of the account that you signed in with. To keep things simple, we merged it into your existing {{.BrandName}} account.</p>
      <p>Your primary email is now <strong>{{.PrimaryEmail}}</strong>. You can sign in with either email — same account.</p>
      <p style="font-size:13px;color:#666;">If you didn't expect this, contact <a href="mailto:{{.SupportEmail}}">{{.SupportEmail}}</a> immediately.</p>
    </div>
  </body>
</html>`

const mergeNoticeText = `Your {{.BrandName}} accounts were merged.

We detected that {{.MatchedEmail}} is a verified email of the account that you
signed in with.
We merged it into your existing {{.BrandName}} account so you don't need to
juggle two profiles. Your primary email is now {{.PrimaryEmail}}.

If you didn't expect this, contact {{.SupportEmail}} immediately.
`

// RenderMergeNotice renders the post-merge notification email.
func RenderMergeNotice(d MergeNoticeData) (subject, htmlBody, textBody string, err error) {
	if d.BrandName == "" {
		d.BrandName = "iogrid"
	}
	if d.SupportEmail == "" {
		d.SupportEmail = "support@iogrid.org"
	}
	var hb, tb bytes.Buffer
	if t, err := template.New("h").Parse(mergeNoticeHTML); err == nil {
		_ = t.Execute(&hb, d)
	} else {
		return "", "", "", err
	}
	if t, err := textTemplate.New("t").Parse(mergeNoticeText); err == nil {
		_ = t.Execute(&tb, d)
	} else {
		return "", "", "", err
	}
	subject = fmt.Sprintf("Your %s accounts were merged", d.BrandName)
	return subject, hb.String(), tb.String(), nil
}
