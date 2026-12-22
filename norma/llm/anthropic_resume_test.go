package llm

import (
	"encoding/json"
	"testing"
)

func TestAnthropicThinkingDisabledConfigStripsThinkingBlocks(t *testing.T) {
	p := &anthropicProvider{cfg: Config{Model: "claude-sonnet-4", ThinkingType: "disabled"}}
	req := CompletionRequest{
		Messages: []Message{
			UserText("hello"),
			{Role: RoleAssistant, Content: []ContentBlock{
				{Type: BlockThinking, Thinking: "secret", Signature: "sig1"},
				TextBlock("hi"),
			}},
			UserText("continue"),
		},
	}
	raw, err := p.buildBody(req, false)
	if err != nil {
		t.Fatalf("buildBody: %v", err)
	}
	var body struct {
		Thinking *anthropicThinking `json:"thinking"`
		Messages []Message          `json:"messages"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if body.Thinking == nil || body.Thinking.Type != "disabled" {
		t.Fatalf("expected thinking.type=disabled, got %+v", body.Thinking)
	}
	for _, m := range body.Messages {
		for _, b := range m.Content {
			if b.Type == BlockThinking || b.Type == BlockRedactedThinking {
				t.Fatalf("thinking block leaked when ThinkingType=disabled: %+v", b)
			}
		}
	}
}

func TestAnthropicOrdersThinkingFirstAndMergesConsecutiveUsers(t *testing.T) {
	p := &anthropicProvider{cfg: Config{Model: "claude-sonnet-4", ThinkingType: "enabled"}}
	req := CompletionRequest{
		Messages: []Message{
			UserText("run probe"),
			{Role: RoleAssistant, Content: []ContentBlock{
				TextBlock("calling tool"),
				{Type: BlockThinking, Thinking: "signed thought", Signature: "sig-ok"},
				{Type: BlockToolUse, ID: "tu_1", Name: "Bash", Input: json.RawMessage(`{"command":"id"}`)},
			}},
			{Role: RoleUser, Content: []ContentBlock{
				{Type: BlockToolResult, ToolUseID: "tu_1", Content: []ContentBlock{TextBlock("uid=0")}},
			}},
			UserText("human reply"),
		},
	}
	raw, err := p.buildBody(req, false)
	if err != nil {
		t.Fatalf("buildBody: %v", err)
	}
	var body struct {
		Messages []Message `json:"messages"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(body.Messages) != 3 {
		t.Fatalf("expected 3 messages after merging consecutive user turns, got %d: %+v", len(body.Messages), body.Messages)
	}
	asst := body.Messages[1]
	if len(asst.Content) != 3 {
		t.Fatalf("expected 3 blocks (signed thinking + text + tool_use), got %d: %+v", len(asst.Content), asst.Content)
	}
	if asst.Content[0].Type != BlockThinking || asst.Content[0].Signature != "sig-ok" {
		t.Fatalf("first assistant block must be signed thinking, got %+v", asst.Content[0])
	}
	mergedUser := body.Messages[2]
	if mergedUser.Role != RoleUser || len(mergedUser.Content) != 2 || mergedUser.Content[0].Type != BlockToolResult || mergedUser.Content[1].Text != "human reply" {
		t.Fatalf("consecutive user messages not merged cleanly: %+v", mergedUser)
	}
}
