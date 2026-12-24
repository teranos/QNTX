package claudecode

import (
	"encoding/json"
	"strings"
)

// "governance needs to be observable"

// 「[Opus 5.6, Fable 5.2] HookSaid is what a hook told the agent, and on which event.」
type HookSaid struct{ Event, Says string }

// 「[Opus 5.6, Fable 5.2] HooksSaid is each thing m says a hook told the agent, in the words the agent was told it: what it」
// 「[Opus 5.6, Fable 5.2] added to what the agent reads, what kept the agent from ending its turn, and the tool call it refused.」
func HooksSaid(m Message) []HookSaid {
	switch m.Type {
	case "attachment":
		return attached(m.Attachment)
	case "system":
		if m.Subtype == "hook_response" {
			return printed(m.HookEvent, m.Output)
		}
	case "user":
		return refused(m)
	}
	return nil
}

// 「[Opus 5.6, Fable 5.2] attached is an attachment of a session's own log.」
func attached(raw json.RawMessage) []HookSaid {
	var a struct {
		Type          string          `json:"type"`
		HookEvent     string          `json:"hookEvent"`
		Content       json.RawMessage `json:"content"`
		Message       string          `json:"message"`
		BlockingError struct {
			BlockingError string `json:"blockingError"`
		} `json:"blockingError"`
	}
	if json.Unmarshal(raw, &a) != nil {
		return nil
	}
	switch a.Type {
	case "hook_additional_context":
		var lines []string
		if json.Unmarshal(a.Content, &lines) != nil {
			return nil
		}
		return saidOn(a.HookEvent, lines...)
	case "hook_blocking_error":
		return saidOn(a.HookEvent, a.BlockingError.BlockingError)
	case "hook_stopped_continuation":
		return saidOn(a.HookEvent, a.Message)
	}
	return nil
}

// 「[Opus 5.6, Fable 5.2] printed is what a hook printed, as Claude Code reads it.」
func printed(event, output string) []HookSaid {
	var said struct {
		Reason   string `json:"reason"`
		Specific struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if json.Unmarshal([]byte(output), &said) != nil {
		return nil
	}
	return saidOn(event, said.Specific.AdditionalContext, said.Reason)
}

// 「[Opus 5.6, Fable 5.2] refused is each tool call of a user message that a hook refused: Claude Code answers the call with」
// "PreToolUse:<tool> hook error: " and what the hook said.
func refused(m Message) []HookSaid {
	said := []HookSaid{}
	for _, block := range m.Blocks() {
		if block.Type != "tool_result" || !block.IsError {
			continue
		}
		named, says, found := strings.Cut(block.Said(), " hook error: ")
		event, _, _ := strings.Cut(named, ":")
		if found && event == "PreToolUse" {
			said = append(said, saidOn(event, says)...)
		}
	}
	return said
}

func saidOn(event string, says ...string) []HookSaid {
	said := []HookSaid{}
	for _, each := range says {
		if each = strings.TrimSpace(each); each != "" {
			said = append(said, HookSaid{Event: event, Says: each})
		}
	}
	return said
}
