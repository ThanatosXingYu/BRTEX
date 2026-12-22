// Package hook provides Go-native lifecycle hooks (FR-08): callbacks fired at
// eight points in the agent loop that can observe state, block or rewrite tool
// calls, inject context, and gate the Stop transition. A Registry implements
// harness.HookRunner, so wiring it into a Session needs no glue.
package hook

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Autumn-27/norma/llm"
)

// EventType enumerates the eight hook points (FR-08.2).
type EventType string

const (
	PreToolUse         EventType = "PreToolUse"
	PostToolUse        EventType = "PostToolUse"
	PostToolUseFailure EventType = "PostToolUseFailure"
	UserPromptSubmit   EventType = "UserPromptSubmit"
	SessionStart       EventType = "SessionStart"
	SessionEnd         EventType = "SessionEnd"
	Stop               EventType = "Stop"
	SubagentStart      EventType = "SubagentStart"
)

// Event is the payload passed to a hook. Which fields are set depends on Type.
type Event struct {
	Type      EventType
	ToolName  string
	Input     json.RawMessage
	Result    json.RawMessage
	IsError   bool
	Prompt    string
	AgentType string
	Messages  []llm.Message
}

// Result is a hook's response (FR-08.3).
type Result struct {
	// Decision is "block" to halt the action; "", "approve" and "allow" continue. For
	// PreToolUse that list is a fail-closed allowlist: any other value also blocks, so a
	// typo ("deny", "Block") cannot let a call through. Stop only acts on "block".
	Decision string
	// Message explains a block (shown to the model).
	Message string
	// UpdatedInput optionally rewrites a tool's input (PreToolUse). It must be valid
	// JSON, or the call is blocked. The next hook in the chain sees this input.
	UpdatedInput json.RawMessage
	// AdditionalContext is injected into the conversation (UserPromptSubmit, Stop).
	AdditionalContext string
	// PreventContinuation, on a Stop hook, hard-terminates the loop
	// (stop_hook_prevented) even if other logic would continue. A "block"
	// decision instead forces the loop to continue with AdditionalContext
	// injected (stop_hook_blocking).
	PreventContinuation bool
}

func (r Result) blocked() bool { return r.Decision == "block" }

// preToolVerdict classifies a PreToolUse result fail-closed: only "", "approve" and
// "allow" let the call continue; "block" and any other value block it. A rewrite must be
// valid JSON, or the call is blocked rather than run on a corrupt input. It is separate
// from blocked(), which Stop relies on with its own semantics (only an exact "block").
func (r Result) preToolVerdict() (block bool, msg string) {
	switch r.Decision {
	case "", "approve", "allow":
		if len(r.UpdatedInput) > 0 && !json.Valid(r.UpdatedInput) {
			return true, "hook returned an invalid UpdatedInput (not valid JSON)"
		}
		return false, ""
	case "block":
		return true, r.Message
	default:
		return true, fmt.Sprintf("hook returned unknown decision %q (want \"\", \"approve\", \"allow\" or \"block\")", r.Decision)
	}
}

// Func is a single hook callback.
type Func func(ctx context.Context, ev Event) Result

// Registry holds hooks by event type and implements harness.HookRunner.
type Registry struct {
	byType map[EventType][]Func
}

// NewRegistry builds an empty registry.
func NewRegistry() *Registry { return &Registry{byType: map[EventType][]Func{}} }

// On registers a hook for an event type.
func (r *Registry) On(t EventType, f Func) *Registry {
	r.byType[t] = append(r.byType[t], f)
	return r
}

func (r *Registry) run(ctx context.Context, t EventType, ev Event) []Result {
	ev.Type = t
	var out []Result
	for _, f := range r.byType[t] {
		out = append(out, f(ctx, ev))
	}
	return out
}

// callHook runs one hook and turns a panic into an error. recover only works in the
// goroutine that panicked, so the deferred recover sits here and the hook runs on the
// caller's goroutine, like every other hook call in this package.
func callHook(ctx context.Context, f Func, ev Event) (res Result, err error) {
	defer func() {
		if p := recover(); p != nil {
			res, err = Result{}, fmt.Errorf("hook panicked: %v", p)
		}
	}()
	return f(ctx, ev), nil
}

// --- harness.HookRunner implementation ---

// PreToolUse runs the PreToolUse hooks as a chain, in registration order: each hook
// sees the input as the previous one left it (not the original), and the first block
// halts the chain, so later hooks do not run for that call. The input returned is the
// one the harness validates and permission-checks before the tool runs.
//
// A hook that rewrites the input should be registered before the hooks that judge it:
// register validators (policy and security checks) LAST, so they see the final input.
// A validator registered earlier only vets what it was shown, and a later hook can
// still replace it.
//
// The result is fail-closed (see Result.Decision and preToolVerdict): an unknown
// decision, invalid UpdatedInput JSON or a panicking hook blocks the call.
//
// Pending: there is no per-hook timeout. A hook that never returns stalls the turn;
// hooks must also be safe to call concurrently (read-only tools can run in parallel).
func (r *Registry) PreToolUse(ctx context.Context, name string, input []byte) (bool, string, []byte) {
	cur := input
	var updated []byte
	for _, f := range r.byType[PreToolUse] {
		// Each hook gets its own copy, so editing the slice in place cannot change the
		// call without going through UpdatedInput (and its validation).
		ev := Event{Type: PreToolUse, ToolName: name, Input: append(json.RawMessage(nil), cur...)}
		res, err := callHook(ctx, f, ev)
		if err != nil {
			return true, "a PreToolUse hook failed; the call was blocked", nil
		}
		if block, msg := res.preToolVerdict(); block {
			return true, msg, nil
		}
		if len(res.UpdatedInput) > 0 {
			cur = append([]byte(nil), res.UpdatedInput...)
			updated = cur
		}
	}
	return false, "", updated
}

// PostToolUse runs PostToolUse hooks (and PostToolUseFailure on error).
func (r *Registry) PostToolUse(ctx context.Context, name string, input, result []byte, isErr bool) {
	ev := Event{ToolName: name, Input: input, Result: result, IsError: isErr}
	r.run(ctx, PostToolUse, ev)
	if isErr {
		r.run(ctx, PostToolUseFailure, ev)
	}
}

// Stop runs Stop hooks and reports two distinct outcomes: a hook may
// hard-terminate the loop (preventContinuation), or it
// may force the loop to continue by emitting blocking errors injected as
// messages (FR-08.4). preventContinuation wins if any hook sets it.
func (r *Registry) Stop(ctx context.Context, messages []llm.Message) (prevent bool, blockingErrors []string, message string) {
	for _, res := range r.run(ctx, Stop, Event{Messages: messages}) {
		if res.PreventContinuation {
			return true, nil, res.Message
		}
		if res.blocked() {
			msg := res.AdditionalContext
			if msg == "" {
				msg = res.Message
			}
			blockingErrors = append(blockingErrors, msg)
		}
	}
	return false, blockingErrors, ""
}

// --- fired by agentcore / subagent ---

// FireUserPromptSubmit runs UserPromptSubmit hooks and returns concatenated
// additional context to inject (empty if none).
func (r *Registry) FireUserPromptSubmit(ctx context.Context, prompt string) string {
	var ctxAdd string
	for _, res := range r.run(ctx, UserPromptSubmit, Event{Prompt: prompt}) {
		if res.AdditionalContext != "" {
			ctxAdd += res.AdditionalContext + "\n"
		}
	}
	return ctxAdd
}

// FireSessionStart / FireSessionEnd are fire-and-forget notifications.
func (r *Registry) FireSessionStart(ctx context.Context) { r.run(ctx, SessionStart, Event{}) }
func (r *Registry) FireSessionEnd(ctx context.Context)   { r.run(ctx, SessionEnd, Event{}) }

// FireSubagentStart notifies that a subagent is starting.
func (r *Registry) FireSubagentStart(ctx context.Context, agentType string) {
	r.run(ctx, SubagentStart, Event{AgentType: agentType})
}
