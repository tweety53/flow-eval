package harness

import "testing"

func TestParseClaudeJSON(t *testing.T) {
	raw := []byte(`{"result":"ok","is_error":false,"total_cost_usd":0.012,"usage":{"input_tokens":100,"output_tokens":40,"cache_read_input_tokens":50}}`)
	resp, err := parseClaudeJSON(raw)
	if err != nil {
		t.Fatalf("parseClaudeJSON: %v", err)
	}
	if resp.Text != "ok" || resp.CostUSD != 0.012 || resp.InputTokens != 150 || resp.OutputTokens != 40 {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestParseCodexJSONL(t *testing.T) {
	raw := []byte("{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"hello\"}}\n{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":200,\"output_tokens\":30}}\n")
	resp, err := parseCodexJSONL(raw)
	if err != nil {
		t.Fatalf("parseCodexJSONL: %v", err)
	}
	if resp.Text != "hello" || resp.InputTokens != 200 || resp.OutputTokens != 30 {
		t.Fatalf("unexpected response: %+v", resp)
	}
}
