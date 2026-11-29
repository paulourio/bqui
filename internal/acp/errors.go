package acp

import (
	"fmt"
	"strings"
	"time"
)

// Kind classifies a failure so the caller can pick the box text and the
// recovery (docs/compose.md, Failure handling).
type Kind int

// The kinds of Kind.
const (
	KindNotFound     Kind = iota + 1 // binary missing or not executable
	KindExited                       // process exited before answering initialize
	KindNotACP                       // not an ACP agent, or an unsupported protocol version
	KindStartTimeout                 // no initialize or session/new reply in time
	KindAuth                         // the agent is not logged in (-32000); the process was stopped
	KindAgent                        // the agent reported an error, such as exhausted credits
	KindModel                        // the requested model is not offered
	KindTooLarge                     // the reply is over MaxReplyBytes; the request was cancelled
	KindMalformed                    // an oversized line, bad JSON, or too many unknown messages; the process was stopped
	KindFlood                        // too many messages in one request; the request was cancelled
	KindDied                         // the process stopped while bqui was waiting on it
	KindEmpty                        // the turn ended without text
	KindTimeout                      // a prompt timeout fired; the request was cancelled
	KindCanceled                     // the caller's context ended; the request was cancelled
	KindUnavailable                  // repeated start failures; nothing starts until Reset
)

// Error is a failed agent operation. Its message is the text the Compose
// box shows.
type Error struct {
	Kind    Kind
	Agent   string // the program's base name, such as kiro-cli
	Message string // the agent's own message, cut to maxAgentMessage
	Code    int    // JSON-RPC error code, when the agent sent one
	Exit    string // how the process ended, such as "status 2"
	Stderr  []string
	Tools   int           // tool requests refused during the turn (KindEmpty)
	Limit   time.Duration // the timeout that fired, or the start timeout
	Which   string        // which prompt timeout fired: "first text", "silence" or "total"
	Err     error
}

const (
	maxAgentMessage = 300
	stderrTailLines = 20
)

func (e *Error) Error() string {
	a := e.Agent
	if a == "" {
		a = "the agent"
	}

	switch e.Kind {
	case KindNotFound:
		return a + " not found"
	case KindExited:
		return fmt.Sprintf("%s exited (%s)", a, e.Exit)
	case KindNotACP:
		return a + " did not answer as an ACP agent" + suffix(e.Message)
	case KindStartTimeout:
		if e.Limit == 0 {
			return a + " did not start in time"
		}

		return fmt.Sprintf("%s did not start within %s", a, e.Limit)
	case KindAuth, KindAgent:
		return firstNonEmpty(e.Message, a+" reported an error")
	case KindModel:
		return e.Message
	case KindTooLarge:
		return fmt.Sprintf("Reply over %d MiB", MaxReplyBytes>>20)
	case KindMalformed:
		return a + " sent a malformed message" + suffix(e.Message)
	case KindFlood:
		return a + " sent too many updates"
	case KindDied:
		if e.Exit != "" {
			return fmt.Sprintf("%s stopped unexpectedly (%s)", a, e.Exit)
		}

		return a + " stopped unexpectedly"
	case KindEmpty:
		if e.Tools > 0 {
			return "The agent tried to use tools instead of answering"
		}

		return "The agent's reply was empty"
	case KindTimeout:
		if e.Which == "first text" {
			return fmt.Sprintf("No reply after %s", e.Limit)
		}

		return fmt.Sprintf("No reply for %s (%s timeout)", e.Limit, e.Which)
	case KindCanceled:
		return "Stopped"
	case KindUnavailable:
		return "Compose unavailable" + suffix(e.Message)
	default:
		return a + ": unknown failure"
	}
}

func (e *Error) Unwrap() error { return e.Err }

func suffix(s string) string {
	if s == "" {
		return ""
	}

	return ": " + s
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}

	return ""
}

// cutMessage trims an agent message for display.
func cutMessage(s string) string {
	s = strings.TrimSpace(cleanText(s))
	if r := []rune(s); len(r) > maxAgentMessage {
		return string(r[:maxAgentMessage-1]) + "…"
	}

	return s
}
