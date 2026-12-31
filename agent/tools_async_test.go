package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	actool "github.com/Autumn-27/norma/tool"
)

func TestGraphWriteToolsDoNotWaitForTaskResume(t *testing.T) {
	tests := []struct {
		name  string
		tool  func(*ToolSet) actool.CoreTool
		input string
	}{
		{
			name:  "set_goals",
			tool:  func(ts *ToolSet) actool.CoreTool { return ts.SetGoalsTool() },
			input: `{"text":"finish the remaining work"}`,
		},
		{
			name:  "add_intent",
			tool:  func(ts *ToolSet) actool.CoreTool { return ts.addIntent() },
			input: `{"summary":"continue the remaining work"}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ts := NewToolSet(guardTaskStore(t), "human")
			resumeStarted := make(chan struct{})
			releaseResume := make(chan struct{})
			resumeFinished := make(chan struct{})
			released := false
			defer func() {
				if !released {
					close(releaseResume)
				}
			}()
			ts.SetResumeTask(func() {
				close(resumeStarted)
				<-releaseResume
				close(resumeFinished)
			})

			tool := tc.tool(ts)
			type callResult struct {
				result actool.Result
				err    error
			}
			done := make(chan callResult, 1)
			go func() {
				result, err := tool.Call(context.Background(), json.RawMessage(tc.input), nil)
				done <- callResult{result: result, err: err}
			}()

			select {
			case <-resumeStarted:
			case <-time.After(2 * time.Second):
				t.Fatal("task resume callback did not start")
			}

			var got callResult
			select {
			case got = <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("tool waited for task resume to finish")
			}
			if got.err != nil {
				t.Fatalf("tool transport error: %v", got.err)
			}
			if got.result.IsError {
				t.Fatalf("tool returned an error: %s", got.result.Flatten())
			}

			close(releaseResume)
			released = true
			select {
			case <-resumeFinished:
			case <-time.After(2 * time.Second):
				t.Fatal("task resume callback did not finish after release")
			}
		})
	}
}
