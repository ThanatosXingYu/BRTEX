package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"strings"
)

// openaiResponsesProvider speaks the OpenAI Responses API (POST /v1/responses),
// a different wire protocol from Chat Completions: the system prompt is a
// top-level `instructions`, history is a flat `input` array of items
// (message / function_call / function_call_output), tools are flattened, the
// output cap is `max_output_tokens`, reasoning strength is `reasoning.effort`,
// and streaming uses many named SSE events (response.output_text.delta, …)
// instead of choices[].delta. It translates all of that to and from the neutral
// content-block model so the harness is unchanged.
//
// It is stateless: store is false and the full history is sent every call, so it
// composes with the host's own transcript/compaction (no previous_response_id).
type openaiResponsesProvider struct{ cfg Config }

// ---- request ----

type orReq struct {
	PromptCacheKey  string        `json:"prompt_cache_key,omitempty"`
	Model           string        `json:"model"`
	Instructions    string        `json:"instructions,omitempty"`
	Input           []orInputItem `json:"input"`
	Tools           []orTool      `json:"tools,omitempty"`
	MaxOutputTokens int           `json:"max_output_tokens,omitempty"`
	Reasoning       *orReasoning  `json:"reasoning,omitempty"`
	Temperature     *float64      `json:"temperature,omitempty"`
	Stream          bool          `json:"stream"`
	Store           bool          `json:"store"`
}

type orReasoning struct {
	Effort string `json:"effort"`
}

// orInputItem is a union: a message (Role+Content string, no Type) or a typed
// function_call / function_call_output item. omitempty keeps each shape minimal
// so the API sees exactly one well-formed variant per item.
type orInputItem struct {
	Type             string       `json:"type,omitempty"`
	Role             string       `json:"role,omitempty"`
	Content          any          `json:"content,omitempty"`
	CallID           string       `json:"call_id,omitempty"`
	Name             string       `json:"name,omitempty"`
	Arguments        string       `json:"arguments,omitempty"`
	Output           string       `json:"output,omitempty"`
	ID               string       `json:"id,omitempty"`
	EncryptedContent string       `json:"encrypted_content,omitempty"`
	Summary          []orTextPart `json:"summary,omitempty"`
}

type orTextPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type orTool struct {
	Type        string         `json:"type"` // "function"
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

func (p *openaiResponsesProvider) buildBody(req CompletionRequest, stream bool) ([]byte, error) {
	body := orReq{
		PromptCacheKey:  req.PromptCacheKey,
		Model:           p.cfg.Model,
		Instructions:    joinSystem(req.System),
		Input:           toResponsesInput(req.Messages, req.Thinking != "disabled"),
		MaxOutputTokens: req.MaxTokens,
		Temperature:     req.Temperature,
		Stream:          stream,
		Store:           false, // stateless: full history sent each call
	}
	// reasoning.effort is the Responses equivalent of reasoning_effort. A
	// per-request "disabled" (compaction's summary call) suppresses it; otherwise
	// send it only when configured.
	if req.Thinking != "disabled" && p.cfg.ReasoningEffort != "" {
		body.Reasoning = &orReasoning{Effort: p.cfg.ReasoningEffort}
	}
	for _, t := range req.Tools {
		body.Tools = append(body.Tools, orTool{Type: "function", Name: t.Name, Description: t.Description, Parameters: t.InputSchema})
	}
	return json.Marshal(body)
}

const responsesReasoningSigPrefix = "openai-responses:v1:"

// responsesReasoningState is the small amount of provider state that is not
// represented by the neutral thinking text. DeepSeek's Responses endpoint
// requires reasoning_text to be replayed, and OpenAI endpoints that use
// encrypted reasoning require the item id and encrypted_content as well.
type responsesReasoningState struct {
	ID               string `json:"id,omitempty"`
	EncryptedContent string `json:"encrypted_content,omitempty"`
}

func encodeResponsesReasoningState(id, encryptedContent string) string {
	if id == "" && encryptedContent == "" {
		return ""
	}
	state, _ := json.Marshal(responsesReasoningState{ID: id, EncryptedContent: encryptedContent})
	return responsesReasoningSigPrefix + base64.RawURLEncoding.EncodeToString(state)
}

func decodeResponsesReasoningState(sig string) responsesReasoningState {
	if !strings.HasPrefix(sig, responsesReasoningSigPrefix) {
		return responsesReasoningState{}
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(sig, responsesReasoningSigPrefix))
	if err != nil {
		return responsesReasoningState{}
	}
	var state responsesReasoningState
	if json.Unmarshal(raw, &state) != nil {
		return responsesReasoningState{}
	}
	return state
}

func responsesReasoningItem(b ContentBlock) (orInputItem, bool) {
	state := decodeResponsesReasoningState(b.Signature)
	if strings.TrimSpace(b.Thinking) == "" && state.ID == "" && state.EncryptedContent == "" {
		return orInputItem{}, false
	}
	item := orInputItem{
		Type:             "reasoning",
		ID:               state.ID,
		EncryptedContent: state.EncryptedContent,
	}
	if strings.TrimSpace(b.Thinking) != "" {
		item.Content = []orTextPart{{Type: "reasoning_text", Text: b.Thinking}}
	}
	return item, true
}

// toResponsesInput flattens neutral messages into Responses input items. The
// Responses API is stateless here (store=false), so reasoning must be replayed
// explicitly: DeepSeek's thinking mode rejects a continuation whose previous
// reasoning_text was dropped.
//
// Each function_call must also stay immediately before its
// function_call_output. Some models emit a text block AFTER a tool_use in the
// same assistant turn (thinking → tool_use → text). Emitting blocks literally
// would inject an assistant message between the call and its output, which
// DeepSeek rejects with "No tool output found for tool call ...". We therefore
// canonicalize each assistant turn to reasoning → text → function_call* and
// each following user turn to function_call_output* → text. Orphan call/output
// pairs are omitted so resumed or compacted histories cannot poison every
// subsequent request.
func toResponsesInput(msgs []Message, replayThinking bool) []orInputItem {
	outputIDs := make(map[string]bool)
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type == BlockToolResult && b.ToolUseID != "" {
				outputIDs[b.ToolUseID] = true
			}
		}
	}

	var out []orInputItem
	emittedCalls := make(map[string]bool)
	for _, m := range msgs {
		switch m.Role {
		case RoleAssistant:
			var text strings.Builder
			var toolUses []ContentBlock
			for _, b := range m.Content {
				switch b.Type {
				case BlockThinking:
					if replayThinking {
						if item, ok := responsesReasoningItem(b); ok {
							out = append(out, item)
						}
					}
				case BlockText:
					text.WriteString(b.Text)
				case BlockToolUse:
					// An unanswered tool call is invalid input for the Responses
					// API. Omitting it is safer than making the whole task fail.
					if b.ID != "" && outputIDs[b.ID] {
						toolUses = append(toolUses, b)
					}
				}
			}
			// Keep assistant text before the calls. A text block stored after a
			// tool_use in the neutral message would otherwise break call/output
			// adjacency on the Responses wire.
			if s := text.String(); s != "" {
				out = append(out, orInputItem{Role: string(RoleAssistant), Content: s})
			}
			for _, b := range toolUses {
				args := string(b.Input)
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				out = append(out, orInputItem{Type: "function_call", CallID: b.ID, Name: b.Name, Arguments: args})
				emittedCalls[b.ID] = true
			}
		case RoleUser:
			var text strings.Builder
			var results []ContentBlock
			for _, b := range m.Content {
				switch b.Type {
				case BlockText:
					text.WriteString(b.Text)
				case BlockToolResult:
					if emittedCalls[b.ToolUseID] {
						results = append(results, b)
					}
				}
			}
			// Results first: they directly follow the function_call item emitted
			// by the preceding assistant message.
			for _, b := range results {
				out = append(out, orInputItem{Type: "function_call_output", CallID: b.ToolUseID, Output: flattenText(b.Content)})
			}
			if s := text.String(); s != "" {
				out = append(out, orInputItem{Role: string(RoleUser), Content: s})
			}
		}
	}
	return out
}

func (p *openaiResponsesProvider) setHeaders(r *http.Request) {
	r.Header.Set("content-type", "application/json")
	r.Header.Set("authorization", "Bearer "+p.cfg.APIKey)
}

// ---- streaming ----

func (p *openaiResponsesProvider) Stream(ctx context.Context, req CompletionRequest) iter.Seq2[StreamEvent, error] {
	return func(yield func(StreamEvent, error) bool) {
		body, err := p.buildBody(req, true)
		if err != nil {
			yield(StreamEvent{}, err)
			return
		}
		resp, err := doStream(ctx, p.cfg, p.cfg.BaseURL+"/responses", body, func(r *http.Request) {
			p.setHeaders(r)
			r.Header.Set("accept", "text/event-stream")
		}, "openai-responses")
		if err != nil {
			yield(StreamEvent{}, err)
			return
		}
		defer resp.Body.Close()
		scan := newSSEScanner(resp.Body)
		for {
			event, data, serr := scan.next()
			if serr == io.EOF {
				return
			}
			if serr != nil {
				yield(StreamEvent{}, serr)
				return
			}
			if data == "" {
				continue
			}
			ev, ok, perr := parseResponsesFrame(event, data)
			if perr != nil {
				yield(StreamEvent{}, perr)
				return
			}
			if !ok {
				continue
			}
			if !yield(ev, nil) {
				return
			}
		}
	}
}

// parseResponsesFrame maps one named Responses SSE event to a neutral
// StreamEvent. Unrecognized events (response.created, *.in_progress, item.done,
// content_part.*, etc.) return ok=false and are skipped.
func parseResponsesFrame(event, data string) (StreamEvent, bool, error) {
	// The event name is authoritative; some gateways omit the SSE `event:` line
	// and put the discriminator only in the JSON `type` field, so fall back to it.
	var f struct {
		Type string `json:"type"`
		// output_item.added/done: item carries provider state. A reasoning item's
		// id and encrypted_content are required when replaying stored Responses.
		Item struct {
			Type             string `json:"type"`
			ID               string `json:"id"`
			EncryptedContent string `json:"encrypted_content"`
			CallID           string `json:"call_id"`
			Name             string `json:"name"`
			Arguments        string `json:"arguments"`
		} `json:"item"`
		Delta    string `json:"delta"` // *_text.delta / function_call_arguments.delta
		Response struct {
			Status            string `json:"status"`
			IncompleteDetails *struct {
				Reason string `json:"reason"`
			} `json:"incomplete_details"`
			Usage *orUsage `json:"usage"`
		} `json:"response"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(data), &f); err != nil {
		return StreamEvent{}, false, nil // tolerate keepalives / non-JSON
	}
	kind := event
	if kind == "" {
		kind = f.Type
	}
	switch kind {
	case "response.output_item.added":
		if f.Item.Type == "function_call" {
			return StreamEvent{Type: SEToolUseStart, ToolID: f.Item.CallID, ToolName: f.Item.Name}, true, nil
		}
		if f.Item.Type == "reasoning" {
			if sig := encodeResponsesReasoningState(f.Item.ID, f.Item.EncryptedContent); sig != "" {
				return StreamEvent{Type: SEThinkingSignature, Text: sig}, true, nil
			}
		}
	case "response.output_item.done":
		if f.Item.Type == "reasoning" {
			if sig := encodeResponsesReasoningState(f.Item.ID, f.Item.EncryptedContent); sig != "" {
				return StreamEvent{Type: SEThinkingSignature, Text: sig}, true, nil
			}
		}
	case "response.output_text.delta":
		if f.Delta != "" {
			return StreamEvent{Type: SETextDelta, Text: f.Delta}, true, nil
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if f.Delta != "" {
			return StreamEvent{Type: SEThinkingDelta, Text: f.Delta}, true, nil
		}
	case "response.function_call_arguments.delta":
		if f.Delta != "" {
			return StreamEvent{Type: SEToolInputJSON, Text: f.Delta}, true, nil
		}
	case "response.completed", "response.incomplete":
		ev := StreamEvent{Type: SEMessageDelta, StopReason: "end_turn"}
		if f.Response.IncompleteDetails != nil && f.Response.IncompleteDetails.Reason == "max_output_tokens" {
			ev.StopReason = "max_tokens"
		}
		if f.Response.Usage != nil {
			ev.Usage = f.Response.Usage.norm()
		}
		return ev, true, nil
	case "response.failed", "error":
		msg := "stream error"
		if f.Error != nil {
			msg = f.Error.Message
		}
		return StreamEvent{}, false, fmt.Errorf("openai-responses: %s", msg)
	}
	return StreamEvent{}, false, nil
}

// ---- non-streaming ----

func (p *openaiResponsesProvider) Complete(ctx context.Context, req CompletionRequest) (Message, string, Usage, error) {
	body, err := p.buildBody(req, false)
	if err != nil {
		return Message{}, "", Usage{}, err
	}
	resp, err := doStream(ctx, p.cfg, p.cfg.BaseURL+"/responses", body, func(r *http.Request) {
		p.setHeaders(r)
		r.Header.Set("accept", "application/json")
	}, "openai-responses")
	if err != nil {
		return Message{}, "", Usage{}, err
	}
	defer resp.Body.Close()
	raw, err := readBody(resp.Body, maxResponseBytes)
	if err != nil {
		return Message{}, "", Usage{}, err
	}
	return parseResponsesResponse(raw)
}

type orUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	InputTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

// norm maps Responses usage to the canonical Usage. InputTokens already counts
// the full input including cached tokens (OpenAI semantics); CacheReadTokens is
// the cached subset.
func (u orUsage) norm() Usage {
	return Usage{
		InputTokens:     u.InputTokens,
		OutputTokens:    u.OutputTokens,
		CacheReadTokens: u.InputTokensDetails.CachedTokens,
	}
}

// parseResponsesResponse decodes a non-streaming /v1/responses body into the
// neutral Message: output message text → text block, reasoning summary →
// thinking block, function_call → tool_use block (ID = call_id).
func parseResponsesResponse(raw []byte) (Message, string, Usage, error) {
	var r struct {
		Output []struct {
			Type             string `json:"type"`
			Role             string `json:"role"`
			ID               string `json:"id"`
			EncryptedContent string `json:"encrypted_content"`
			Content          []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Summary []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"summary"`
			CallID    string `json:"call_id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"output"`
		Status            string `json:"status"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Usage *orUsage `json:"usage"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return Message{}, "", Usage{}, fmt.Errorf("openai-responses: decode response: %w (body: %s)", err, truncate(string(raw), 500))
	}
	if r.Error != nil {
		return Message{}, "", Usage{}, fmt.Errorf("openai-responses: %s", r.Error.Message)
	}
	var usage Usage
	if r.Usage != nil {
		usage = r.Usage.norm()
	}
	var blocks []ContentBlock
	hasToolCall := false
	for _, item := range r.Output {
		switch item.Type {
		case "message":
			for _, c := range item.Content {
				if c.Type == "output_text" && c.Text != "" {
					blocks = append(blocks, TextBlock(c.Text))
				}
			}
		case "reasoning":
			// A reasoning item carries its thinking in `summary` (summary_text parts)
			// and/or in `content` (reasoning_text parts). The streaming path already
			// accepts both — response.reasoning_summary_text.delta and
			// response.reasoning_text.delta — so read both here too; taking only
			// `summary` drops the whole turn's thinking on models that fill `content`.
			var think strings.Builder
			for _, s := range item.Summary {
				think.WriteString(s.Text)
			}
			for _, c := range item.Content {
				if c.Type == "reasoning_text" {
					think.WriteString(c.Text)
				}
			}
			sig := encodeResponsesReasoningState(item.ID, item.EncryptedContent)
			if think.Len() > 0 || sig != "" {
				blocks = append(blocks, ContentBlock{Type: BlockThinking, Thinking: think.String(), Signature: sig})
			}
		case "function_call":
			args := item.Arguments
			if strings.TrimSpace(args) == "" {
				args = "{}"
			}
			blocks = append(blocks, ContentBlock{Type: BlockToolUse, ID: item.CallID, Name: item.Name, Input: []byte(args)})
			hasToolCall = true
		}
	}
	stop := "end_turn"
	if hasToolCall {
		stop = "tool_use"
	}
	if r.IncompleteDetails != nil && r.IncompleteDetails.Reason == "max_output_tokens" {
		stop = "max_tokens"
	}
	return Message{Role: RoleAssistant, Content: blocks}, stop, usage, nil
}
