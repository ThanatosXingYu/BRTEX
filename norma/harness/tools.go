package harness

import (
	"encoding/json"
	"fmt"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	"github.com/Autumn-27/norma/tool"
)

// rawInputTool is the optional opt-out from schema validation. Discovered by
// assertion rather than declared on tool.CoreTool, so hosts implementing that
// interface are unaffected.
type rawInputTool interface{ AcceptsRawInput() bool }

func acceptsRawInput(t tool.CoreTool) bool {
	r, ok := t.(rawInputTool)
	return ok && r.AcceptsRawInput()
}

// validateToolInput applies the schema gate (FR-04.5) unless the tool opted out of it
// (see rawInputTool). It is shared by the first validation and by the re-validation of
// a rewritten input.
func validateToolInput(t tool.CoreTool, input json.RawMessage) error {
	if acceptsRawInput(t) {
		return nil
	}
	return tool.ValidateInput(t.InputSchema(), input)
}

// execOne resolves a single tool call (pre-tool hook first, then schema validation
// and the permission check on the resulting input) and runs it, returning a
// tool_result block and any extra messages the tool injects after its result
// (Result.Extra — e.g. the Skill tool's instructions message). It never panics;
// failures become error results. It is safe to call from the streaming
// executor's goroutines (read-only access to loop config; permission/hook
// callbacks are the host's responsibility to make safe).
func (l *loop) execOne(use llm.ContentBlock, emitProgress func(tool.ProgressInfo)) (llm.ContentBlock, []llm.Message) {
	t, ok := l.in.Tools.Get(use.Name)
	if !ok {
		return llm.ToolResultText(use.ID, fmt.Sprintf("Error: unknown tool %q", use.Name), true), nil
	}
	input := use.Input

	// Pre-tool hook. It runs first, so that the schema gate and the permission
	// pipeline below judge the input that will actually execute: a rewrite applied
	// after approval would let a hook swap an approved call for another one, past
	// the tool's own hard-deny rules. Hooks see the model's input unvalidated.
	if l.in.Hooks != nil {
		if block, msg, updated := l.in.Hooks.PreToolUse(l.ctx, use.Name, input); block {
			return llm.ToolResultText(use.ID, "Blocked by hook: "+msg, true), nil
		} else if len(updated) > 0 {
			input = updated
		}
	}

	// Schema validation (FR-04.5).
	//
	// A tool may opt out by reporting AcceptsRawInput: it parses its own
	// arguments and would rather repair a malformed call than have it rejected
	// here, where the only possible answer is a generic error. The schema is
	// still advertised to the model either way — see tool.Spec.RawInput.
	if err := validateToolInput(t, input); err != nil {
		return llm.ToolResultText(use.ID, "Error: invalid tool input: "+err.Error(), true), nil
	}

	mode := l.in.PermissionMode
	if l.in.PermissionModeFunc != nil {
		mode = l.in.PermissionModeFunc()
	}
	pc := permission.Context{
		Mode:       mode,
		WorkingDir: l.in.WorkingDir,
		Allowed:    l.in.Allowed,
		Disallowed: l.in.Disallowed,
	}
	dec := permission.Evaluate(l.ctx, permission.Request{
		ToolName:     use.Name,
		Input:        input,
		IsReadOnly:   t.IsReadOnly(input),
		ToolDecision: t.CheckPermissions(l.ctx, input, pc),
		Ctx:          pc,
		Ask:          l.in.CanUseTool,
	})
	if dec.Behavior != permission.Allow {
		msg := dec.Message
		if msg == "" {
			msg = "denied"
		}
		return llm.ToolResultText(use.ID, "Tool call was not permitted: "+msg, true), nil
	}
	// A decision can carry a rewritten input: the host's approval callback (the user
	// edited the call) or the tool's own CheckPermissions (pipeline stage 3). The
	// pipeline above never judged it, so judge it here: it must satisfy the schema, and
	// the tool's own hard-deny rules must hold. Only Deny counts on this re-check: an
	// Ask would re-prompt for a call that was already approved.
	if len(dec.UpdatedInput) > 0 {
		if err := validateToolInput(t, dec.UpdatedInput); err != nil {
			return llm.ToolResultText(use.ID, "Error: invalid tool input: "+err.Error(), true), nil
		}
		if re := t.CheckPermissions(l.ctx, dec.UpdatedInput, pc); re.Behavior == permission.Deny {
			msg := re.Message
			if msg == "" {
				msg = "denied"
			}
			return llm.ToolResultText(use.ID, "Tool call was not permitted: "+msg, true), nil
		}
		input = dec.UpdatedInput
	}

	tc := &tool.ToolContext{
		WorkingDir:     l.in.WorkingDir,
		AgentID:        l.in.AgentID,
		ToolUseID:      use.ID,
		Emit:           emitProgress,
		OutputDir:      l.in.ToolOutputDir,
		MaxOutputChars: l.in.MaxToolOutputChars,
		Tasks:          l.in.Tasks,
		Env:            l.in.BashEnv,
	}
	// Framing adds bytes after the cap; hold them back from the head budget
	// (tools that Capture themselves see the same reduced cap).
	if l.in.UntrustedOutputBoundary {
		tc.MaxOutputChars = boundaryCap(tool.MaxOutput(tc), boundaryReserve(l.in.ToolOutputDir))
	}
	// toolCtx carries the run's MaxDuration deadline, so a tool that overruns the
	// wall-clock budget is interrupted here (the turn loop then enters wrap-up). During
	// the wrap-up phase toolCtx is the live parent ctx, so settlement tools run freely.
	res, err := t.Call(l.getToolCtx(), input, tc)
	if err != nil {
		res = tool.Errorf("Error: " + err.Error())
	}
	// Global output cap at the single post-tool choke point: EVERY tool —
	// built-in, MCP, custom, host — is bounded here regardless of whether it
	// remembered to Capture itself, so no tool can overflow the context window
	// (the failure mode that motivated this net). CaptureOnce is idempotent:
	// output a tool already spilled/truncated carries a marker and is left
	// untouched, so this never double-truncates or double-spills.
	res = capOutput(tc, res, l.in.UntrustedOutputBoundary)

	if l.in.Hooks != nil {
		raw, _ := json.Marshal(res.Flatten())
		l.in.Hooks.PostToolUse(l.ctx, use.Name, input, raw, res.IsError)
	}

	content := res.Content
	if len(content) == 0 {
		content = []llm.ContentBlock{llm.TextBlock("(no output)")}
	}
	return llm.ContentBlock{Type: llm.BlockToolResult, ToolUseID: use.ID, Content: content, IsError: res.IsError}, res.Extra
}

// capOutput runs every text block of a tool result through the idempotent
// output cap (tool.CaptureOnce). Non-text blocks pass through untouched. It is
// the one place that guarantees no tool's output — however constructed — can
// blow past the context budget. When boundary is set, each text block is then
// framed as untrusted data (see wrapUntrusted) under one fresh nonce per call.
func capOutput(tc *tool.ToolContext, res tool.Result, boundary bool) tool.Result {
	for i, b := range res.Content {
		if b.Type == llm.BlockText {
			res.Content[i].Text = tool.CaptureOnce(tc, b.Text)
		}
	}
	if !boundary {
		return res
	}
	nonce, err := newBoundaryNonce()
	if err != nil {
		return tool.Errorf("Error: cannot frame tool output as untrusted: " + err.Error())
	}
	for i, b := range res.Content {
		if b.Type == llm.BlockText {
			res.Content[i].Text = wrapUntrusted(nonce, b.Text)
		}
	}
	return res
}
