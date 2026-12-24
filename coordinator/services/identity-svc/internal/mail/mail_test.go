package mail

import (
	"strings"
	"testing"
)

func TestRenderMagicLink_SignIn(t *testing.T) {
	subject, html, text, err := RenderMagicLink(LinkData{
		URL:       "https://iogrid.org/v1/auth/magic-link/complete?token=abc",
		ExpiresIn: "10 minutes",
		Intent:    "signin",
	})
	if err != nil {
		t.Fatalf("RenderMagicLink: %v", err)
	}
	if !strings.Contains(subject, "iogrid") {
		t.Errorf("subject missing brand: %q", subject)
	}
	if !strings.Contains(html, "Sign in to iogrid") {
		t.Errorf("html missing sign-in line")
	}
	if !strings.Contains(html, "abc") {
		t.Errorf("html missing token URL")
	}
	if !strings.Contains(text, "10 minutes") {
		t.Errorf("text body missing expiry copy")
	}
}

func TestRenderMagicLink_StepUp_HasConfirmCopy(t *testing.T) {
	_, html, text, err := RenderMagicLink(LinkData{
		URL:       "https://example.org/x",
		ExpiresIn: "10 minutes",
		Intent:    "step_up",
	})
	if err != nil {
		t.Fatalf("RenderMagicLink: %v", err)
	}
	if !strings.Contains(html, "privileged operation") {
		t.Errorf("step-up html missing privileged-op copy")
	}
	if !strings.Contains(text, "privileged operation") {
		t.Errorf("step-up text missing privileged-op copy")
	}
}

func TestRenderMergeNotice_HasBothEmails(t *testing.T) {
	subject, html, _, err := RenderMergeNotice(MergeNoticeData{
		MatchedEmail: "alice@work.example",
		PrimaryEmail: "alice@example.com",
	})
	if err != nil {
		t.Fatalf("RenderMergeNotice: %v", err)
	}
	if !strings.Contains(subject, "merged") {
		t.Errorf("subject missing 'merged': %q", subject)
	}
	if !strings.Contains(html, "alice@work.example") || !strings.Contains(html, "alice@example.com") {
		t.Errorf("html missing both addresses: %q", html)
	}
}
