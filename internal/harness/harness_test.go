package harness

import "testing"

func TestNewHarness(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"claude", "claude"},
		{"agy", "agy"},
	} {
		h, err := New(tc.in)
		if err != nil {
			t.Fatalf("New(%q): %v", tc.in, err)
		}
		if h.Name() != tc.want {
			t.Fatalf("New(%q).Name() = %q, want %q", tc.in, h.Name(), tc.want)
		}
	}
	for _, name := range []string{"codex", "claude-code"} {
		if _, err := New(name); err == nil {
			t.Errorf("New(%q) succeeded, want an error", name)
		}
	}
}

func TestParseClaude(t *testing.T) {
	raw := []byte(`{"type":"result","result":"ok","is_error":false,"total_cost_usd":0.012,"usage":{"input_tokens":100,"output_tokens":40,"cache_read_input_tokens":50}}`)
	resp, err := parseClaude("sonnet", raw)
	if err != nil {
		t.Fatalf("parseClaude: %v", err)
	}
	if resp.Text != "ok" || resp.CostUSD != 0.012 || resp.InputTokens != 150 || resp.OutputTokens != 40 {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestParseAgy(t *testing.T) {
	raw := []byte(`{"event":"result","result":{"conversation_id":"abc","status":"SUCCESS","response":"OK\n","usage":{"input_tokens":20000,"output_tokens":200,"thinking_tokens":100,"cache_read_tokens":5000}}}`)
	resp, err := parseAgy("gemini-4-neon-low", raw)
	if err != nil {
		t.Fatalf("parseAgy: %v", err)
	}
	if resp.Text != "OK\n" || resp.InputTokens != 25000 || resp.OutputTokens != 200 || resp.CostUSD <= 0 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if _, err := parseAgy("gemini-4-neon-low", []byte(`{"event":"result","result":{"status":"ERROR","error":"quota exceeded"}}`)); err == nil {
		t.Fatal("expected error for non-SUCCESS status")
	}
}

func TestEstimateCostOrdering(t *testing.T) {
	carbon := EstimateCost("gemini-4-carbon-low", 1_000_000, 0, 1_000_000)
	neon := EstimateCost("gemini-4-neon-low", 1_000_000, 0, 1_000_000)
	hydrogen := EstimateCost("gemini-4-hydrogen-low", 1_000_000, 0, 1_000_000)
	if !(carbon > neon && neon > hydrogen) {
		t.Fatalf("expected carbon > neon > hydrogen, got carbon=%.2f neon=%.2f hydrogen=%.2f", carbon, neon, hydrogen)
	}
	if got := EstimateCost("claude-opus-5-6", 1_000_000, 1_000_000, 1_000_000); got != 24.2 {
		t.Fatalf("claude-opus-5-6 = %.2f, want 24.20", got)
	}
	if got := EstimateCost("claude-sonnet-5-6", 1_000_000, 1_000_000, 1_000_000); got != 12.1 {
		t.Fatalf("claude-sonnet-5-6 = %.2f, want 12.10", got)
	}
}
