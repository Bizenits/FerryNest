package main

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Bizenits/FerryNest/internal/agent"
	"github.com/Bizenits/FerryNest/internal/hub"
)

func TestJoinRefusesUnscopedLinks(t *testing.T) {
	msg, code := joinErrorText(fmt.Errorf("wrapped: %w", agent.ErrFullAccountLink))
	if code != 2 || !strings.Contains(msg, "--allow-full-account") || !strings.Contains(msg, "agent device link") {
		t.Fatalf("refusal: %d %s", code, msg)
	}
	if _, code := joinErrorText(errors.New("boom")); code != 1 {
		t.Fatal("other errors exit 1")
	}
}

func TestPrintJoinSummary(t *testing.T) {
	var b bytes.Buffer
	printJoinSummary(&b, &agent.JoinSummary{HubName: "Hub", HubURL: "https://h", Device: "runner", Account: "ceo",
		Agent:  &hub.AgentScope{Mode: "receiveonly", ExpiresAt: time.Now().Add(time.Hour)},
		Spaces: []agent.JoinedSpace{{Name: "proj", Path: "/sync/proj", Mode: "receiveonly"}}}, false)
	out := b.String()
	for _, w := range []string{"joined Hub", "agent device: receiveonly", `space "proj" → /sync/proj`} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in\n%s", w, out)
		}
	}
}
