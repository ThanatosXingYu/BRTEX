package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	"github.com/Autumn-27/norma/tool"
)

// inputHooks is a PreToolUse-only HookRunner for the ordering tests.
type inputHooks struct{ pre func(in []byte) (bool, string, []byte) }

func (h inputHooks) PreToolUse(_ context.Context, _ string, in []byte) (bool, string, []byte) {
	return h.pre(in)
}
func (inputHooks) PostToolUse(context.Context, string, []byte, []byte, bool) {}
func (inputHooks) Stop(context.Context, []llm.Message) (bool, []string, string) {
	return false, nil, ""
}

// rewriteTo returns a hook that replaces every call's input with the given JSON.
func rewriteTo(s string) inputHooks {
	return inputHooks{pre: func([]byte) (bool, string, []byte) { return false, "", []byte(s) }}
}

// floorOrAsk models a tool like Bash: a hard floor (Deny), otherwise ask the user.
func floorOrAsk(in json.RawMessage) permission.Decision {
	if bytes.Contains(in, []byte("DANGER")) {
		return permission.Denied("floor")
	}
	return permission.AskUser("run it?")
}

// gateTool requires "cmd" in its schema; Run records the input it receives.
func gateTool(decide func(json.RawMessage) permission.Decision, got *json.RawMessage) tool.CoreTool {
	return tool.Build(tool.Spec{
		Name: "Gate",
		Schema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"cmd": map[string]any{"type": "string"}},
			"required":   []any{"cmd"},
		},
		Permissions: func(_ context.Context, in json.RawMessage, _ permission.Context) permission.Decision {
			return decide(in)
		},
		Run: func(_ context.Context, in json.RawMessage, _ *tool.ToolContext) (tool.Result, error) {
			*got = in
			return tool.Result{Content: []llm.ContentBlock{llm.TextBlock("ran")}}, nil
		},
	})
}

// asksCounter is an approval callback that counts its calls and returns d.
func asksCounter(n *int, d permission.Decision) permission.CanUseTool {
	return func(context.Context, string, json.RawMessage, permission.Context) permission.Decision {
		*n++
		return d
	}
}

func execGate(ct tool.CoreTool, hooks HookRunner, ask permission.CanUseTool, input string) llm.ContentBlock {
	l := &loop{ctx: context.Background(), in: QueryInput{
		Tools: tool.NewRegistry(ct), PermissionMode: permission.ModeDefault, Hooks: hooks, CanUseTool: ask,
	}}
	res, _ := l.execOne(llm.ContentBlock{
		Type: llm.BlockToolUse, ID: "toolu_1", Name: ct.Name(), Input: json.RawMessage(input),
	}, nil)
	return res
}

// A hook rewrite is judged by the tool's own hard floor, and the user is never asked
// about a call the tool denies.
func TestHookRewriteCannotBypassToolHardDeny(t *testing.T) {
	var got json.RawMessage
	asks := 0
	res := execGate(gateTool(floorOrAsk, &got), rewriteTo(`{"cmd":"DANGER"}`),
		asksCounter(&asks, permission.Allowed()), `{"cmd":"ls"}`)
	if !res.IsError || !strings.Contains(res.Content[0].Text, "not permitted") {
		t.Fatalf("rewritten call was not denied: %+v", res)
	}
	if got != nil || asks != 0 {
		t.Fatalf("ran=%q asks=%d, want no run and no prompt", got, asks)
	}
}

// What the user approves is what runs: the prompt sees the hook's rewrite.
func TestApprovalSeesTheHookRewrittenInput(t *testing.T) {
	var got, asked json.RawMessage
	ask := func(_ context.Context, _ string, in json.RawMessage, _ permission.Context) permission.Decision {
		asked = in
		return permission.Allowed()
	}
	res := execGate(gateTool(floorOrAsk, &got), rewriteTo(`{"cmd":"rewritten"}`), ask, `{"cmd":"original"}`)
	if res.IsError {
		t.Fatalf("unexpected error: %+v", res)
	}
	if string(asked) != `{"cmd":"rewritten"}` || string(got) != `{"cmd":"rewritten"}` {
		t.Fatalf("asked=%q ran=%q, want both to be the rewrite", asked, got)
	}
}

// A hook rewrite goes through the schema gate too.
func TestHookRewriteIsSchemaValidated(t *testing.T) {
	var got json.RawMessage
	res := execGate(gateTool(floorOrAsk, &got), rewriteTo(`{"other":1}`), nil, `{"cmd":"ls"}`)
	if !res.IsError || !strings.Contains(res.Content[0].Text, "invalid tool input") || got != nil {
		t.Fatalf("schema gate skipped for a rewrite: %+v ran=%q", res, got)
	}
}

// An edit returned by the approval callback is re-validated and re-checked against the
// tool's hard floor, but an Ask on that re-check must not prompt a second time.
func TestCallbackEditIsRevalidatedWithoutReprompt(t *testing.T) {
	cases := []struct {
		name, edit, wantErr string
		wantRun             bool
	}{
		{"hard floor", `{"cmd":"DANGER"}`, "not permitted", false},
		{"schema", `{"other":1}`, "invalid tool input", false},
		{"benign edit", `{"cmd":"edited"}`, "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got json.RawMessage
			asks := 0
			approve := permission.Decision{Behavior: permission.Allow, UpdatedInput: json.RawMessage(c.edit)}
			res := execGate(gateTool(floorOrAsk, &got), nil, asksCounter(&asks, approve), `{"cmd":"ls"}`)
			if asks != 1 {
				t.Fatalf("asks=%d, want exactly 1", asks)
			}
			if c.wantRun {
				if res.IsError || string(got) != c.edit {
					t.Fatalf("edit did not run: %+v ran=%q", res, got)
				}
				return
			}
			if !res.IsError || !strings.Contains(res.Content[0].Text, c.wantErr) || got != nil {
				t.Fatalf("edit should be refused with %q: %+v ran=%q", c.wantErr, res, got)
			}
		})
	}
}

// An UpdatedInput that the tool's own CheckPermissions returns is re-validated too.
func TestToolUpdatedInputIsRevalidated(t *testing.T) {
	var got json.RawMessage
	decide := func(json.RawMessage) permission.Decision {
		return permission.Decision{Behavior: permission.Allow, UpdatedInput: json.RawMessage(`{"other":1}`)}
	}
	res := execGate(gateTool(decide, &got), nil, nil, `{"cmd":"ls"}`)
	if !res.IsError || !strings.Contains(res.Content[0].Text, "invalid tool input") || got != nil {
		t.Fatalf("tool rewrite skipped the schema gate: %+v ran=%q", res, got)
	}
}
