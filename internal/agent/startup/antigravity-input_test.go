package agentstartup

import (
	"bytes"
	"testing"
	"time"
)

func TestAntigravityInputStartsOneExchangeWindow(t *testing.T) {
	t.Parallel()
	var terminal bytes.Buffer
	input := antigravityInput{pty: &terminal, startupUntil: time.Now().Add(time.Second)}
	_, _ = input.Write([]byte("\r"))
	if !input.exchangeDeadline().IsZero() {
		t.Fatal("unrelated Enter extended startup")
	}
	input.setAuthorizing(true)
	_, _ = input.Write([]byte("fake-code"))
	if !input.exchangeDeadline().IsZero() {
		t.Fatal("typing a code extended startup before submission")
	}
	_, _ = input.Write([]byte("\r"))
	first := input.exchangeDeadline()
	if !first.After(input.startupUntil) {
		t.Fatal("no bounded exchange window for the authorization submission")
	}
	_, _ = input.Write([]byte("\n"))
	if !input.exchangeDeadline().Equal(first) || terminal.String() != "\rfake-code\r\n" {
		t.Fatal("repeat Enter changed the deadline or altered the input")
	}
}

func TestAntigravityInputKeepsExpiredDeadline(t *testing.T) {
	t.Parallel()
	var terminal bytes.Buffer
	input := antigravityInput{pty: &terminal, startupUntil: time.Now().Add(-time.Second)}
	input.setAuthorizing(true)
	_, _ = input.Write([]byte("\r"))
	if !input.exchangeDeadline().IsZero() {
		t.Fatal("a submission after startup expired reopened observation")
	}
}
