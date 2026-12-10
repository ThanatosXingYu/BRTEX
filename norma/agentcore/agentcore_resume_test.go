package agentcore

import (
	"encoding/json"
	"testing"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
)

func TestCleanResumedDropsOrphansEmptySignatureAndPreservesAskOperatorResume(t *testing.T) {
	// Case 1: non-trailing orphan tool_use + orphan tool_result + unsigned BlockThinking are stripped.
	msgs := []llm.Message{
		llm.UserText("start"),
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.BlockThinking, Thinking: "unsigned", Signature: ""},
			{Type: llm.BlockThinking, Thinking: "signed", Signature: "sig1"},
			llm.TextBlock("step 1"),
			{Type: llm.BlockToolUse, ID: "orphan_use", Name: "Bash", Input: json.RawMessage(`{"command":"ls"}`)},
		}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{
			{Type: llm.BlockToolResult, ToolUseID: "orphan_res", Content: []llm.ContentBlock{llm.TextBlock("stale")}},
			llm.TextBlock("human follow-up"),
		}},
	}
	cleaned := cleanResumed(msgs)
	if len(cleaned) != 3 {
		t.Fatalf("expected 3 messages, got %d: %+v", len(cleaned), cleaned)
	}
	if len(cleaned[1].Content) != 2 || cleaned[1].Content[0].Signature != "sig1" {
		t.Fatalf("expected unsigned thinking + orphan tool_use stripped, got %+v", cleaned[1].Content)
	}
	for _, b := range cleaned[2].Content {
		if b.Type == llm.BlockToolResult {
			t.Fatalf("orphan tool_result was not stripped: %+v", cleaned[2])
		}
	}

	// Case 2: ask_operator pause writes synthetic "tool execution interrupted" tool_result;
	// on Resume + human message, the pair stays intact.
	dir := t.TempDir()
	store := transcript.NewStore(dir)
	sid := "ask-op-resume"
	w := store.NewWriter(sid, "")
	for _, m := range []llm.Message{
		llm.UserText("probe target"),
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.BlockToolUse, ID: "ask_1", Name: "ask_operator", Input: json.RawMessage(`{"question":"new url?"}`)},
		}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{
			{Type: llm.BlockToolResult, ToolUseID: "ask_1", IsError: true, Content: []llm.ContentBlock{llm.TextBlock("tool execution interrupted")}},
		}},
	} {
		w.RecordMessage(m, llm.Usage{})
	}

	s := NewSession(Options{Transcript: store})
	defer s.Close()
	if err := s.Resume(sid); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if len(s.Messages()) != 3 {
		t.Fatalf("expected 3 paired messages after ask_operator resume, got %d: %+v", len(s.Messages()), s.Messages())
	}
	if len(s.Messages()[1].ToolUses()) != 1 || s.Messages()[2].Content[0].ToolUseID != "ask_1" {
		t.Fatalf("ask_operator tool_use/tool_result pair broken: %+v", s.Messages())
	}
}
