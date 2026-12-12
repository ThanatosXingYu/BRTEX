package db

import (
	"errors"
	"testing"
)

func TestUpdateLLMPoolOrder(t *testing.T) {
	d, err := Open(scratchDSN(t, "llm_pool_order"))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = d.Close() })

	active, err := d.SaveProfile(&LLMProfile{Name: "pool-active", Format: "openai", Model: "a", APIKey: "ka"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := d.SaveProfile(&LLMProfile{Name: "pool-other", Format: "openai", Model: "b", APIKey: "kb"})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetActiveProfile(active); err != nil {
		t.Fatal(err)
	}

	entries := []LLMPoolOrderEntry{
		{ID: active, Priority: 2, PoolExclude: false},
		{ID: other, Priority: 1, PoolExclude: true},
	}
	if err := d.UpdateLLMPoolOrder(entries); err != nil {
		t.Fatal(err)
	}
	profiles, err := d.ListProfiles()
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]*LLMProfile{}
	for _, p := range profiles {
		got[p.ID] = p
	}
	if p := got[active]; p == nil || p.Priority != 2 || p.PoolExclude {
		t.Fatalf("active profile = %+v, want priority=2 included", p)
	}
	if p := got[other]; p == nil || p.Priority != 1 || !p.PoolExclude {
		t.Fatalf("other profile = %+v, want priority=1 excluded", p)
	}

	if err := d.UpdateLLMPoolOrder(entries[:1]); !errors.Is(err, ErrLLMPoolOrderMismatch) {
		t.Fatalf("partial order error=%v, want ErrLLMPoolOrderMismatch", err)
	}
	bad := []LLMPoolOrderEntry{
		{ID: other, Priority: 2},
		{ID: active, Priority: 1},
	}
	if err := d.UpdateLLMPoolOrder(bad); !errors.Is(err, ErrLLMPoolOrderMismatch) {
		t.Fatalf("active-not-first error=%v, want ErrLLMPoolOrderMismatch", err)
	}
}
