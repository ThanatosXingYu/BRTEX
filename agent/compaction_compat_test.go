package agent

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/llm"
)

type markedCompatProvider struct {
	llm.Provider
	calls atomic.Int32
	err   error
}

// singleAttemptCompactor isolates tests about call ordering, cancellation, and
// atomic persistence from BRTEX's production retry policy. Retry behavior has
// dedicated coverage below.
func singleAttemptCompactor(prov llm.Provider, model string) *Compactor {
	c := NewCompactor(prov, model)
	c.compressAttempts = 1
	c.compressBackoff = 0
	return c
}

func (p *markedCompatProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls.Add(1)
	return llm.Message{}, "", llm.Usage{}, p.err
}

// When the server LLM runtime already retried a between_tools rejection, the
// compactor's standalone fallback must not retry it a second time.
func TestCompactorSkipsBetweenToolsRetryAlreadyHandledByRuntime(t *testing.T) {
	base := errors.New(`anthropic: status 400: To turn thinking off on this model, send "thinking": {"type": "between_tools"} instead of {"type": "disabled"}.`)
	prov := &markedCompatProvider{err: llmpolicy.MarkThinkingCompatibilityRetried(base)}
	c := NewCompactor(prov, "test-model")
	g, b, nodes := sampleCompactionInputs()
	if _, err := c.compress(context.Background(), g, b, nodes); err == nil {
		t.Fatal("expected the marked rejection to surface")
	}
	if got := prov.calls.Load(); got != 1 {
		t.Fatalf("physical calls = %d, want 1 (runtime already retried)", got)
	}
	// A bare provider error (no marker) still gets the fallback retry.
	provPlain := &markedCompatProvider{err: base}
	cPlain := NewCompactor(provPlain, "test-model")
	if _, err := cPlain.compress(context.Background(), g, b, nodes); err == nil {
		t.Fatal("expected the bare rejection to surface")
	}
	if got := provPlain.calls.Load(); got != 2 {
		t.Fatalf("standalone provider calls = %d, want 2 (original + fallback retry)", got)
	}
}

// A compatibility rejection returned while the caller context is already
// canceled must not trigger the fallback retry.
func TestCompactorDoesNotRetryBetweenToolsAfterCancellation(t *testing.T) {
	base := errors.New(`anthropic: status 400: To turn thinking off on this model, send "thinking": {"type": "between_tools"} instead of {"type": "disabled"}.`)
	prov := &markedCompatProvider{err: base}
	c := NewCompactor(prov, "test-model")
	g, b, nodes := sampleCompactionInputs()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.compress(ctx, g, b, nodes); err == nil {
		t.Fatal("expected the rejection to surface")
	}
	if got := prov.calls.Load(); got != 0 {
		t.Fatalf("physical calls = %d, want 0 (no call after cancellation)", got)
	}
}

type scriptedCompactionProvider struct {
	llm.Provider
	calls atomic.Int32
	errs  []error
	stop  string
	text  string
}

func (p *scriptedCompactionProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	call := int(p.calls.Add(1))
	if call <= len(p.errs) && p.errs[call-1] != nil {
		return llm.Message{}, "", llm.Usage{}, p.errs[call-1]
	}
	msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock(p.text)}}
	return msg, p.stop, llm.Usage{}, nil
}

func TestCompactorRetriesDroppedStream(t *testing.T) {
	prov := &scriptedCompactionProvider{
		errs: []error{io.ErrUnexpectedEOF, errors.New("stream ended before final event")},
		text: "recovered summary",
	}
	c := NewCompactor(prov, "test-model")
	c.compressBackoff = 0
	g, b, nodes := sampleCompactionInputs()
	body, err := c.compress(context.Background(), g, b, nodes)
	if err != nil || body != "recovered summary" {
		t.Fatalf("compress = %q, %v; want recovered summary", body, err)
	}
	if got := prov.calls.Load(); got != 3 {
		t.Fatalf("physical calls = %d, want 3", got)
	}
}

func TestCompactorCapsTransientRetriesAtThree(t *testing.T) {
	providerErr := errors.New("provider: status 429")
	prov := &scriptedCompactionProvider{errs: []error{providerErr, providerErr, providerErr, providerErr}}
	c := NewCompactor(prov, "test-model")
	c.compressBackoff = 0
	g, b, nodes := sampleCompactionInputs()
	if _, err := c.compress(context.Background(), g, b, nodes); !errors.Is(err, providerErr) {
		t.Fatalf("compress error = %v, want %v", err, providerErr)
	}
	if got := prov.calls.Load(); got != 3 {
		t.Fatalf("physical calls = %d, want 3", got)
	}
}

func TestCompactorDoesNotRetryTruncatedSummary(t *testing.T) {
	prov := &scriptedCompactionProvider{stop: "max_tokens", text: "partial summary"}
	c := NewCompactor(prov, "test-model")
	c.compressBackoff = 0
	g, b, nodes := sampleCompactionInputs()
	if _, err := c.compress(context.Background(), g, b, nodes); err == nil {
		t.Fatal("truncated summary unexpectedly succeeded")
	}
	if got := prov.calls.Load(); got != 1 {
		t.Fatalf("physical calls = %d, want 1", got)
	}
}
