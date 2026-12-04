package context

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	body := ""
	for _, l := range lines {
		body += l + "\n"
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const toolUseLine = `{"type":"assistant","message":{"content":[{"type":"text","text":"我来读一下文件"},{"type":"tool_use","id":"tu1","name":"Read","input":{"file_path":"/a/b.go"}}]}}`
const toolResultLine = `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"package main\nfunc main(){}\n"}]}}`
const userLine = `{"type":"user","message":{"content":"帮我修一下这个 bug"}}`
const mcpLine = `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu2","name":"mcp__postgres__query","input":{"sql":"select 1"}}]}}`

func TestBuildTreeScalesToMeasured(t *testing.T) {
	p := write(t, toolUseLine, toolResultLine, userLine, mcpLine)
	measured := Measured{Input: 1000, CacheRead: 5000, CacheWrite: 0, Output: 200, Calls: 4}
	tree := Build("s1", "proj", []string{"m"}, []string{p}, measured)

	if tree.ContextTokens != 6000 {
		t.Fatalf("context tokens = %d, want 6000", tree.ContextTokens)
	}
	var sum int64
	for _, n := range tree.Nodes {
		sum += n.Tokens
	}
	if sum > tree.ContextTokens {
		t.Fatalf("nodes sum %d must not exceed measured %d", sum, tree.ContextTokens)
	}
	if tree.Scale != 0 && tree.Scale != 1 {
		t.Fatalf("scale should be 0 or 1 when estimate is below measured, got %v", tree.Scale)
	}
}

func TestBuildSeparatesMCPFromTools(t *testing.T) {
	p := write(t, toolUseLine, toolResultLine, userLine, mcpLine)
	tree := Build("s2", "proj", nil, []string{p}, Measured{Input: 100})
	names := map[string]bool{}
	for _, n := range tree.Nodes {
		names[n.Name] = true
	}
	if !names["工具结果 · Read"] {
		t.Fatalf("missing tool result node, got %v", names)
	}
	if !names["MCP 调用 · postgres"] {
		t.Fatalf("missing MCP call node, got %v", names)
	}
	if !names["用户消息"] {
		t.Fatalf("missing user message node, got %v", names)
	}
}

func TestResidualIsContextMinusExplained(t *testing.T) {
	p := write(t, userLine)
	tree := Build("s3", "proj", nil, []string{p}, Measured{Input: 10000})
	res := Residual(tree)
	if res.Tokens < 0 {
		t.Fatalf("expected residual >= 0, got %d", res.Tokens)
	}
	var explained int64
	for _, n := range tree.Nodes {
		explained += n.Tokens
	}
	if explained+res.Tokens != tree.ContextTokens {
		t.Fatalf("explained %d + residual %d != %d", explained, res.Tokens, tree.ContextTokens)
	}
}

func TestNoDetailKeepsTotals(t *testing.T) {
	tree := Build("s4", "proj", nil, nil, Measured{Input: 100, CacheRead: 900})
	if tree.ContextTokens != 1000 {
		t.Fatalf("context tokens = %d", tree.ContextTokens)
	}
	if len(tree.Nodes) != 0 || tree.Note == "" {
		t.Fatalf("expected no nodes and a note, got %d nodes note=%q", len(tree.Nodes), tree.Note)
	}
}
