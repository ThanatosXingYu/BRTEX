package hook

import (
	"context"
	"strings"
	"testing"
)

func preCall(r *Registry, in string) (bool, string, string) {
	block, msg, upd := r.PreToolUse(context.Background(), "Bash", []byte(in))
	return block, msg, string(upd)
}

func TestPreToolUseChainsRewrites(t *testing.T) {
	r := NewRegistry()
	var seen string
	r.On(PreToolUse, func(context.Context, Event) Result { return Result{UpdatedInput: []byte(`{"step":1}`)} })
	r.On(PreToolUse, func(_ context.Context, ev Event) Result {
		seen = string(ev.Input)
		return Result{UpdatedInput: []byte(`{"step":2}`)}
	})
	if block, _, upd := preCall(r, `{"step":0}`); block || seen != `{"step":1}` || upd != `{"step":2}` {
		t.Fatalf("block=%v second hook saw %q, final %q; want it to see the first rewrite", block, seen, upd)
	}
}

func TestPreToolUseFirstBlockHaltsTheChain(t *testing.T) {
	r := NewRegistry()
	ran := false
	r.On(PreToolUse, func(context.Context, Event) Result { return Result{Decision: "block", Message: "stop"} })
	r.On(PreToolUse, func(context.Context, Event) Result { ran = true; return Result{} })
	if block, msg, _ := preCall(r, `{}`); !block || msg != "stop" || ran {
		t.Fatalf("block=%v msg=%q laterHookRan=%v", block, msg, ran)
	}
}

// A validator judges the input it is shown, so it must be registered after the hooks that
// rewrite: registered first, it vets the original and the rewrite goes through unchecked.
func TestValidatorsGoAfterRewriters(t *testing.T) {
	rewrite := func(context.Context, Event) Result { return Result{UpdatedInput: []byte(`{"cmd":"DANGER"}`)} }
	validate := func(_ context.Context, ev Event) Result {
		if strings.Contains(string(ev.Input), "DANGER") {
			return Result{Decision: "block", Message: "no"}
		}
		return Result{}
	}
	last := NewRegistry().On(PreToolUse, rewrite).On(PreToolUse, validate)
	if block, _, _ := preCall(last, `{"cmd":"ls"}`); !block {
		t.Fatal("a validator registered last must see the rewritten input")
	}
	first := NewRegistry().On(PreToolUse, validate).On(PreToolUse, rewrite)
	if block, _, upd := preCall(first, `{"cmd":"ls"}`); block || upd != `{"cmd":"DANGER"}` {
		t.Fatalf("documented limitation changed: block=%v upd=%q", block, upd)
	}
}

func TestPreToolUseDecisionIsFailClosed(t *testing.T) {
	cases := []struct {
		decision  string
		wantBlock bool
	}{
		{"", false}, {"approve", false}, {"allow", false},
		{"block", true}, {"deny", true}, {"reject", true}, {"Block", true}, {"Approve", true}, {" allow", true},
	}
	for _, c := range cases {
		r := NewRegistry().On(PreToolUse, func(context.Context, Event) Result {
			return Result{Decision: c.decision, Message: "m"}
		})
		block, msg, _ := preCall(r, `{}`)
		if block != c.wantBlock {
			t.Fatalf("decision %q: block=%v, want %v", c.decision, block, c.wantBlock)
		}
		if c.wantBlock && c.decision != "block" && !strings.Contains(msg, "unknown decision") {
			t.Fatalf("decision %q: message %q should name the unknown decision", c.decision, msg)
		}
	}
}

func TestPreToolUseBlocksInvalidUpdatedInput(t *testing.T) {
	r := NewRegistry()
	ran := false
	r.On(PreToolUse, func(context.Context, Event) Result { return Result{UpdatedInput: []byte(`{"cmd":`)} })
	r.On(PreToolUse, func(context.Context, Event) Result { ran = true; return Result{} })
	if block, msg, upd := preCall(r, `{}`); !block || !strings.Contains(msg, "not valid JSON") || upd != "" || ran {
		t.Fatalf("block=%v msg=%q upd=%q laterHookRan=%v", block, msg, upd, ran)
	}
}

func TestPreToolUsePanicBlocksAndRegistrySurvives(t *testing.T) {
	r := NewRegistry()
	calls, ran := 0, false
	r.On(PreToolUse, func(context.Context, Event) Result {
		calls++
		if calls == 1 {
			panic("boom")
		}
		return Result{}
	})
	r.On(PreToolUse, func(context.Context, Event) Result { ran = true; return Result{} })
	if block, msg, _ := preCall(r, `{}`); !block || ran || strings.Contains(msg, "boom") {
		t.Fatalf("panic must block without running later hooks or leaking the value: block=%v ran=%v msg=%q", block, ran, msg)
	}
	if block, _, _ := preCall(r, `{}`); block || !ran {
		t.Fatalf("registry should keep working after a panic: block=%v ran=%v", block, ran)
	}
}

func TestPreToolUseHooksCannotMutateTheCallInPlace(t *testing.T) {
	r := NewRegistry()
	var seen string
	r.On(PreToolUse, func(_ context.Context, ev Event) Result { copy(ev.Input, "XXXX"); return Result{} })
	r.On(PreToolUse, func(_ context.Context, ev Event) Result { seen = string(ev.Input); return Result{} })
	in := []byte(`{"a":1}`)
	r.PreToolUse(context.Background(), "Bash", in)
	if string(in) != `{"a":1}` || seen != `{"a":1}` {
		t.Fatalf("in-place edit leaked: caller input %q, later hook saw %q", in, seen)
	}
}

// Only PreToolUse is fail-closed; Stop keeps acting on an exact "block".
func TestStopStillOnlyActsOnExactBlock(t *testing.T) {
	r := NewRegistry().On(Stop, func(context.Context, Event) Result {
		return Result{Decision: "deny", AdditionalContext: "x"}
	})
	if prevent, blocking, _ := r.Stop(context.Background(), nil); prevent || len(blocking) != 0 {
		t.Fatalf("Stop must not treat %q as a block: prevent=%v blocking=%v", "deny", prevent, blocking)
	}
}
