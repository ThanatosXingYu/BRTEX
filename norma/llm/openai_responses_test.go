package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestResponsesStreaming drives the Responses SSE event vocabulary through the
// adapter and asserts the neutral message it accumulates: reasoning summary →
// thinking, output_text → text, function_call added + arg deltas → tool_use.
func TestResponsesStreaming(t *testing.T) {
	body := sse2(
		event("response.created", `{"type":"response.created"}`),
		event("response.reasoning_summary_text.delta", `{"type":"response.reasoning_summary_text.delta","delta":"thinking…"}`),
		event("response.output_text.delta", `{"type":"response.output_text.delta","delta":"Hello "}`),
		event("response.output_item.added", `{"type":"response.output_item.added","item":{"type":"function_call","call_id":"call_1","name":"Read"}}`),
		event("response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","delta":"{\"file_path\":\"a\"}"}`),
		event("response.completed", `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":11,"output_tokens":6,"input_tokens_details":{"cached_tokens":3}}}}`),
	)
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			t.Errorf("path=%s", r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Write([]byte(body))
	}))
	defer srv.Close()

	p, _ := NewProvider(Config{Format: FormatOpenAIResponses, BaseURL: srv.URL, APIKey: "k", Model: "m"})
	acc := NewAccumulator()
	var usage Usage
	for ev, err := range p.Stream(context.Background(), CompletionRequest{Messages: []Message{UserText("go")}}) {
		if err != nil {
			t.Fatalf("stream err: %v", err)
		}
		if ev.Type == SEMessageDelta {
			usage = ev.Usage
		}
		acc.Add(ev)
	}
	// stateless wire: store must be false, and the system prompt is top-level.
	if gotBody["store"] != false {
		t.Fatalf("store=%v, want false", gotBody["store"])
	}
	msg := acc.Message()
	if msg.Text() != "Hello " {
		t.Fatalf("text=%q", msg.Text())
	}
	if u := msg.ToolUses(); len(u) != 1 || u[0].ID != "call_1" || u[0].Name != "Read" || string(u[0].Input) != `{"file_path":"a"}` {
		t.Fatalf("tooluse=%+v", u)
	}
	if usage.InputTokens != 11 || usage.OutputTokens != 6 || usage.CacheReadTokens != 3 {
		t.Fatalf("usage=%+v", usage)
	}
}

// TestResponsesComplete verifies the non-streaming path parses output[] items
// (message / reasoning / function_call) and sends a stateless stream:false body.
func TestResponsesComplete(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			t.Errorf("path=%s", r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("content-type", "application/json")
		w.Write([]byte(`{"status":"completed","output":[{"type":"reasoning","summary":[{"type":"summary_text","text":"hmm"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hi"}]},{"type":"function_call","call_id":"c9","name":"Bash","arguments":"{\"command\":\"ls\"}"}],"usage":{"input_tokens":10,"output_tokens":5,"input_tokens_details":{"cached_tokens":2}}}`))
	}))
	defer srv.Close()

	p, _ := NewProvider(Config{Format: FormatOpenAIResponses, BaseURL: srv.URL, APIKey: "k", Model: "m"})
	msg, stop, usage, err := p.Complete(context.Background(), CompletionRequest{Messages: []Message{UserText("go")}})
	if err != nil {
		t.Fatalf("Complete err: %v", err)
	}
	if gotBody["stream"] != false {
		t.Fatalf("stream=%v, want false", gotBody["stream"])
	}
	if msg.Text() != "Hi" {
		t.Fatalf("text=%q", msg.Text())
	}
	var think string
	for _, b := range msg.Content {
		if b.Type == BlockThinking {
			think = b.Thinking
		}
	}
	if think != "hmm" {
		t.Fatalf("thinking=%q", think)
	}
	if u := msg.ToolUses(); len(u) != 1 || u[0].ID != "c9" || u[0].Name != "Bash" {
		t.Fatalf("tooluse=%+v", u)
	}
	if stop != "tool_use" {
		t.Fatalf("stop=%q", stop)
	}
	if usage.InputTokens != 10 || usage.OutputTokens != 5 || usage.CacheReadTokens != 2 {
		t.Fatalf("usage=%+v", usage)
	}
}

// A reasoning item may carry its thinking in `content` (reasoning_text parts)
// instead of `summary`. The streaming path already handles both event kinds;
// the non-streaming parse must not drop the content variant.
func TestResponsesReasoningTextContent(t *testing.T) {
	msg, _, _, err := parseResponsesResponse([]byte(`{"status":"completed","output":[{"type":"reasoning","content":[{"type":"reasoning_text","text":"deep thought"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hi"}]}]}`))
	if err != nil {
		t.Fatalf("parse err: %v", err)
	}
	var think string
	for _, b := range msg.Content {
		if b.Type == BlockThinking {
			think = b.Thinking
		}
	}
	if think != "deep thought" {
		t.Fatalf("thinking=%q", think)
	}
	if msg.Text() != "Hi" {
		t.Fatalf("text=%q", msg.Text())
	}
}

// TestToResponsesInput checks the neutral→input-item translation and the
// canonical ordering that keeps every function_call adjacent to its output.
func TestToResponsesInput(t *testing.T) {
	msgs := []Message{
		UserText("hi"),
		{Role: RoleAssistant, Content: []ContentBlock{
			{Type: BlockThinking, Thinking: "why"},
			{Type: BlockToolUse, ID: "c1", Name: "Bash", Input: []byte(`{"command":"ls"}`)},
			{Type: BlockText, Text: "calling"},
		}},
		{Role: RoleUser, Content: []ContentBlock{ToolResultText("c1", "file.txt", false)}},
	}
	in := toResponsesInput(msgs, true)
	// user message, reasoning, assistant text, function_call, function_call_output.
	if len(in) != 5 {
		t.Fatalf("items=%d: %+v", len(in), in)
	}
	if in[0].Role != "user" || in[0].Content != "hi" {
		t.Fatalf("item0=%+v", in[0])
	}
	if in[1].Type != "reasoning" {
		t.Fatalf("item1=%+v", in[1])
	}
	parts, ok := in[1].Content.([]orTextPart)
	if !ok || len(parts) != 1 || parts[0].Type != "reasoning_text" || parts[0].Text != "why" {
		t.Fatalf("reasoning content=%#v", in[1].Content)
	}
	if in[2].Role != "assistant" || in[2].Content != "calling" {
		t.Fatalf("item2=%+v", in[2])
	}
	if in[3].Type != "function_call" || in[3].CallID != "c1" || in[3].Name != "Bash" {
		t.Fatalf("item3=%+v", in[3])
	}
	if in[4].Type != "function_call_output" || in[4].CallID != "c1" || in[4].Output != "file.txt" {
		t.Fatalf("item4=%+v", in[4])
	}
}

func TestToResponsesInputDropsOrphansAndRespectsThinkingOff(t *testing.T) {
	msgs := []Message{
		UserText("hi"),
		{Role: RoleAssistant, Content: []ContentBlock{
			{Type: BlockThinking, Thinking: "why"},
			{Type: BlockToolUse, ID: "orphan", Name: "Bash", Input: []byte(`{}`)},
		}},
		{Role: RoleUser, Content: []ContentBlock{
			{Type: BlockToolResult, ToolUseID: "stale", Content: []ContentBlock{TextBlock("old")}},
		}},
	}
	in := toResponsesInput(msgs, false)
	if len(in) != 1 || in[0].Role != "user" || in[0].Content != "hi" {
		t.Fatalf("items=%+v, want only the user message", in)
	}
}

// DeepSeek's Responses endpoint streams reasoning_text and then requires that
// exact reasoning item back before a function_call_output. This reproduces the
// wire sequence that broke task 82 and verifies both provider state and call /
// output adjacency survive the round trip.
func TestResponsesDeepSeekReasoningAndToolOrderReplay(t *testing.T) {
	body := sse2(
		event("response.output_item.added", `{"type":"response.output_item.added","item":{"type":"reasoning","id":"rs_1","encrypted_content":"enc_1"}}`),
		event("response.reasoning_text.delta", `{"type":"response.reasoning_text.delta","delta":"inspect the file"}`),
		event("response.output_item.added", `{"type":"response.output_item.added","item":{"type":"function_call","call_id":"call_1","name":"Read"}}`),
		event("response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","delta":"{\"file_path\":\"a\"}"}`),
		event("response.completed", `{"type":"response.completed","response":{"status":"completed"}}`),
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(body))
	}))
	defer srv.Close()

	p, _ := NewProvider(Config{Format: FormatOpenAIResponses, BaseURL: srv.URL, APIKey: "k", Model: "deepseek-flash"})
	acc := NewAccumulator()
	for ev, err := range p.Stream(context.Background(), CompletionRequest{Messages: []Message{UserText("go")}}) {
		if err != nil {
			t.Fatalf("stream err: %v", err)
		}
		acc.Add(ev)
	}
	assistant := acc.Message()
	if len(assistant.Content) != 2 || assistant.Content[0].Type != BlockThinking || assistant.Content[0].Thinking != "inspect the file" {
		t.Fatalf("assistant=%+v", assistant)
	}
	state := decodeResponsesReasoningState(assistant.Content[0].Signature)
	if state.ID != "rs_1" || state.EncryptedContent != "enc_1" {
		t.Fatalf("reasoning state=%+v sig=%q", state, assistant.Content[0].Signature)
	}

	history := []Message{
		UserText("go"),
		assistant,
		{Role: RoleUser, Content: []ContentBlock{ToolResultText("call_1", "contents", false)}},
	}
	rp, ok := p.(*openaiResponsesProvider)
	if !ok {
		t.Fatalf("provider type=%T", p)
	}
	raw, err := rp.buildBody(CompletionRequest{Messages: history}, true)
	if err != nil {
		t.Fatalf("buildBody: %v", err)
	}
	var req struct {
		Input []map[string]any `json:"input"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatalf("request JSON: %v\n%s", err, raw)
	}
	if len(req.Input) != 4 {
		t.Fatalf("input items=%d: %s", len(req.Input), raw)
	}
	reasoning, call, output := req.Input[1], req.Input[2], req.Input[3]
	if reasoning["type"] != "reasoning" || reasoning["id"] != "rs_1" || reasoning["encrypted_content"] != "enc_1" {
		t.Fatalf("reasoning item=%#v", reasoning)
	}
	parts, ok := reasoning["content"].([]any)
	if !ok || len(parts) != 1 {
		t.Fatalf("reasoning content=%#v", reasoning["content"])
	}
	part, _ := parts[0].(map[string]any)
	if part["type"] != "reasoning_text" || part["text"] != "inspect the file" {
		t.Fatalf("reasoning part=%#v", parts[0])
	}
	if call["type"] != "function_call" || call["call_id"] != "call_1" {
		t.Fatalf("call=%#v", call)
	}
	if output["type"] != "function_call_output" || output["call_id"] != "call_1" {
		t.Fatalf("output=%#v", output)
	}
}

// event wraps a data payload with a named SSE event line (Responses uses these).
func event(name, data string) string { return "event: " + name + "\ndata: " + data + "\n" }

// sse2 joins named SSE frames into one response body.
func sse2(frames ...string) string { return strings.Join(frames, "\n") + "\n" }
