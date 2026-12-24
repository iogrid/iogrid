package mail

import (
	"context"
	"errors"
	"testing"
)

func TestMemorySender_CapturesAndContains(t *testing.T) {
	s := &MemorySender{}
	if err := s.Send(context.Background(), Message{To: "a@a.a", Subject: "hi", HTMLBody: "<b>hi</b>", TextBody: "hi"}); err != nil {
		t.Fatal(err)
	}
	if s.LastTo() != "a@a.a" {
		t.Errorf("LastTo: %q", s.LastTo())
	}
	if !s.LastContains("hi") {
		t.Errorf("LastContains hi: false")
	}
	if s.LastContains("nope") {
		t.Errorf("LastContains nope: true")
	}
}

func TestMemorySender_PropagatesFailure(t *testing.T) {
	s := &MemorySender{Fail: errors.New("smtp down")}
	if err := s.Send(context.Background(), Message{To: "a@a.a"}); err == nil {
		t.Fatalf("expected error")
	}
}

func TestNewSMTP_RejectsMissingFrom(t *testing.T) {
	_, err := NewSMTP(Config{Host: "x", Port: 25})
	if err == nil {
		t.Fatalf("expected error when From is empty")
	}
}

func TestNewSMTP_RejectsBadFrom(t *testing.T) {
	_, err := NewSMTP(Config{Host: "x", Port: 25, From: "not-an-email"})
	if err == nil {
		t.Fatalf("expected error when From malformed")
	}
}

func TestNewSMTP_AcceptsValidConfig(t *testing.T) {
	s, err := NewSMTP(Config{Host: "mail.example.org", Port: 587, From: "no-reply@example.org", FromName: "Example", StartTLS: true})
	if err != nil {
		t.Fatalf("NewSMTP: %v", err)
	}
	if s == nil {
		t.Fatalf("nil sender")
	}
}
