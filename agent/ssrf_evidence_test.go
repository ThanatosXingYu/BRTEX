package agent

import (
	"context"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
)

func TestSSRFEvidencePolicyReachesAllRolesAndWorkerSplit(t *testing.T) {
	oldAugment, oldResolve, oldPrompt := ToolAugment(), ToolResolve(), PromptOverride()
	t.Cleanup(func() {
		SetToolAugment(oldAugment)
		SetToolResolve(oldResolve)
		SetPromptOverride(oldPrompt)
	})
	SetToolAugment(func(context.Context, string) ([]actool.CoreTool, DeferredInfo, func()) {
		return nil, DeferredInfo{}, nil
	})
	SetToolResolve(nil)
	SetPromptOverride(func(string) (string, bool) { return "OPERATOR CUSTOM PROMPT", true })

	for _, role := range []string{"worker", "planner", "mainagent", "auto", "pentest", "assistant", "custom-agent"} {
		t.Run(role, func(t *testing.T) {
			_, def, cleanup := AugmentTools(context.Background(), role, nil)
			defer cleanup()

			body := chatSystem(role, "/data", "/work")
			switch role {
			case "worker":
				body = workerSystem("", "", "/data", "/work")
			case "planner":
				body = plannerSystem("goal", "/data", "/work")
			case "mainagent":
				body = mainAgentSystem("goal", "/data", "/work")
			}
			sys, _ := deferredSystem(body, def)
			joined := strings.Join(sys, "\n\n")
			for _, want := range []string{
				"**SSRF evidence policy**",
				"Host header",
				"not SSRF evidence",
				"Do not scan or contact the internal address named in Host",
				"URL, query, or body parameter",
				"target-originated callback",
			} {
				if !strings.Contains(joined, want) {
					t.Errorf("missing %q in %s prompt", want, role)
				}
			}
			if strings.Count(joined, "**SSRF evidence policy**") != 1 {
				t.Fatalf("%s prompt must contain the SSRF evidence policy exactly once", role)
			}
		})
	}

	_, def, cleanup := AugmentTools(context.Background(), "worker", nil)
	defer cleanup()
	static, tail := workerSystemParts("", "", "/data", "/work")
	unsplit, _ := deferredSystem(static+tail, def)
	split, boundary := assembleWorkerSystem(static, tail, def, true)
	if boundary != 1 || len(split) != 2 {
		t.Fatalf("split shape = (%d, %d), want (1, 2)", boundary, len(split))
	}
	if got, want := strings.Join(split, "\n\n"), strings.Join(unsplit, "\n\n"); got != want {
		t.Fatalf("split prompt differs from unsplit:\n--- split\n%s\n--- unsplit\n%s", got, want)
	}
	if !strings.Contains(split[1], "**SSRF evidence policy**") {
		t.Fatalf("SSRF evidence policy must stay in the dynamic segment:\n%s", split[1])
	}
}
