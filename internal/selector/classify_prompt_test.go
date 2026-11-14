package selector

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"frugal-llm/internal/model"
)

func TestBuildClassificationPrompt_FitsAsIs(t *testing.T) {
	segs := []Segment{
		{Tier: TierSystem, Label: "[System]", Text: "You are a helpful assistant."},
		{Tier: TierUser, Label: "[User]", Text: "Hello world"},
	}
	maxChars := 500
	got := BuildClassificationPrompt(segs, maxChars)
	want := "[System] You are a helpful assistant.\n---\n[User] Hello world"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
	if utf8.RuneCountInString(got) > maxChars {
		t.Fatalf("length %d exceeds maxChars %d", utf8.RuneCountInString(got), maxChars)
	}
}

func TestBuildClassificationPrompt_ToolsDroppedOldestFirst(t *testing.T) {
	segs := []Segment{
		{Tier: TierSystem, Label: "[System]", Text: "System instructions"},
		{Tier: TierUser, Label: "[User]", Text: "User prompt"},
		{Tier: TierTool, Label: "[Tool call: search]", Text: "query: golang"},
		{Tier: TierTool, Label: "[Tool result]", Text: "search results 123"},
		{Tier: TierAssistant, Label: "[Assistant]", Text: "Assistant answer"},
	}
	// Total without dropping is 159 runes; dropping the oldest tool leaves 121 runes.
	maxChars := 125
	got := BuildClassificationPrompt(segs, maxChars)
	if utf8.RuneCountInString(got) > maxChars {
		t.Fatalf("length %d exceeds maxChars %d", utf8.RuneCountInString(got), maxChars)
	}
	// Oldest tool call: search should be dropped before tool result
	if strings.Contains(got, "query: golang") || !strings.Contains(got, "search results 123") {
		t.Fatalf("expected oldest tool to be dropped first, got: %s", got)
	}
}

func TestBuildClassificationPrompt_ToolsAndAssistantFullyDropped(t *testing.T) {
	segs := []Segment{
		{Tier: TierSystem, Label: "[System]", Text: "System prompt"},
		{Tier: TierUser, Label: "[User]", Text: "User goal"},
		{Tier: TierAssistant, Label: "[Assistant]", Text: strings.Repeat("A", 200)},
		{Tier: TierTool, Label: "[Tool call: shell]", Text: strings.Repeat("T", 200)},
		{Tier: TierTool, Label: "[Tool result]", Text: strings.Repeat("R", 200)},
	}
	// Small budget so all tools and assistant must be dropped
	maxChars := 80
	got := BuildClassificationPrompt(segs, maxChars)
	if strings.Contains(got, "[Tool call") || strings.Contains(got, "[Assistant]") {
		t.Fatalf("expected all tools and assistant to be dropped, got: %s", got)
	}
	if !strings.Contains(got, "[System]") || !strings.Contains(got, "[User]") {
		t.Fatalf("expected system and user to be preserved, got: %s", got)
	}
	if utf8.RuneCountInString(got) > maxChars {
		t.Fatalf("length %d exceeds maxChars %d", utf8.RuneCountInString(got), maxChars)
	}
}

func TestBuildClassificationPrompt_ShortSystemKeptWhole(t *testing.T) {
	// Case 1 from design doc: Chat app, 300-char system, huge user prompt
	sysText := strings.Repeat("S", 300)
	userText := strings.Repeat("U", 10000)
	segs := []Segment{
		{Tier: TierSystem, Label: "[System]", Text: sysText},
		{Tier: TierUser, Label: "[User]", Text: userText},
	}
	maxChars := 4000
	got := BuildClassificationPrompt(segs, maxChars)

	// System should be kept whole (including its label)
	if !strings.Contains(got, sysText) {
		t.Fatalf("expected short system to be kept whole")
	}
	if utf8.RuneCountInString(got) > maxChars {
		t.Fatalf("length %d exceeds maxChars %d", utf8.RuneCountInString(got), maxChars)
	}
}

func TestBuildClassificationPrompt_BothLongHalfEach(t *testing.T) {
	// Case 2 from design doc: Both long -> half budget each
	sysText := strings.Repeat("S", 20000)
	userText := strings.Repeat("U", 10000)
	segs := []Segment{
		{Tier: TierSystem, Label: "[System]", Text: sysText},
		{Tier: TierUser, Label: "[User]", Text: userText},
	}
	maxChars := 4000
	got := BuildClassificationPrompt(segs, maxChars)

	if utf8.RuneCountInString(got) > maxChars {
		t.Fatalf("length %d exceeds maxChars %d", utf8.RuneCountInString(got), maxChars)
	}
	// System should be truncated with tail marker
	if !strings.Contains(got, truncTailMarker) {
		t.Fatalf("expected system to be truncated with tail marker")
	}
	// User should be truncated with middle marker
	if !strings.Contains(got, truncMiddleMarker) {
		t.Fatalf("expected single oversized user message to have middle marker")
	}
}

func TestBuildClassificationPrompt_ShortUserLongSystem(t *testing.T) {
	// Case 3 from design doc: Short user prompt (500 chars), huge system prompt
	sysText := strings.Repeat("S", 20000)
	userText := strings.Repeat("U", 500)
	segs := []Segment{
		{Tier: TierSystem, Label: "[System]", Text: sysText},
		{Tier: TierUser, Label: "[User]", Text: userText},
	}
	maxChars := 4000
	got := BuildClassificationPrompt(segs, maxChars)

	if utf8.RuneCountInString(got) > maxChars {
		t.Fatalf("length %d exceeds maxChars %d", utf8.RuneCountInString(got), maxChars)
	}
	// User prompt should be kept whole
	if !strings.Contains(got, userText) {
		t.Fatalf("expected short user prompt to be kept whole")
	}
}

func TestBuildClassificationPrompt_FirstVsRecentUserFairShare(t *testing.T) {
	// Multi-turn user messages where middle messages don't fit
	u0 := "First user goal: " + strings.Repeat("1", 500)
	u1 := "Middle message 1: " + strings.Repeat("2", 500)
	u2 := "Middle message 2: " + strings.Repeat("3", 500)
	u3 := "Latest prompt: " + strings.Repeat("4", 500)

	segs := []Segment{
		{Tier: TierUser, Label: "[User]", Text: u0},
		{Tier: TierUser, Label: "[User]", Text: u1},
		{Tier: TierUser, Label: "[User]", Text: u2},
		{Tier: TierUser, Label: "[User]", Text: u3},
	}
	maxChars := 1000
	got := BuildClassificationPrompt(segs, maxChars)

	if utf8.RuneCountInString(got) > maxChars {
		t.Fatalf("length %d exceeds maxChars %d", utf8.RuneCountInString(got), maxChars)
	}
	// Should contain parts of first message and recent message
	if !strings.Contains(got, "First user goal") {
		t.Fatalf("expected initial goal to be represented")
	}
	if !strings.Contains(got, "Latest prompt") {
		t.Fatalf("expected latest prompt to be represented")
	}
}

func TestBuildClassificationPrompt_SingleOversizedUserMessage(t *testing.T) {
	hugeMsg := "HEAD_" + strings.Repeat("M", 5000) + "_TAIL"
	segs := []Segment{
		{Tier: TierUser, Label: "[User]", Text: hugeMsg},
	}
	maxChars := 500
	got := BuildClassificationPrompt(segs, maxChars)

	if utf8.RuneCountInString(got) > maxChars {
		t.Fatalf("length %d exceeds maxChars %d", utf8.RuneCountInString(got), maxChars)
	}
	if !strings.Contains(got, "HEAD_") {
		t.Fatalf("expected head of message to be preserved")
	}
	if !strings.Contains(got, "_TAIL") {
		t.Fatalf("expected tail of message to be preserved")
	}
	if !strings.Contains(got, truncMiddleMarker) {
		t.Fatalf("expected middle truncation marker %q, got: %s", truncMiddleMarker, got)
	}
}

func TestBuildClassificationPrompt_NoUserMessages(t *testing.T) {
	// A request with only system messages
	segs := []Segment{
		{Tier: TierSystem, Label: "[System]", Text: "You are an autonomous agent."},
		{Tier: TierAssistant, Label: "[Assistant]", Text: "I am ready."},
	}
	maxChars := 500
	got := BuildClassificationPrompt(segs, maxChars)
	if !strings.Contains(got, "autonomous agent") {
		t.Fatalf("expected system message to produce usable prompt, got: %s", got)
	}
	if utf8.RuneCountInString(got) > maxChars {
		t.Fatalf("length %d exceeds maxChars %d", utf8.RuneCountInString(got), maxChars)
	}
}

func TestBuildClassificationPrompt_ToolOnlyInput(t *testing.T) {
	segs := []Segment{
		{Tier: TierTool, Label: "[Tool call: shell]", Text: "ls -la"},
		{Tier: TierTool, Label: "[Tool result]", Text: "total 0"},
	}
	maxChars := 500
	got := BuildClassificationPrompt(segs, maxChars)
	if !strings.Contains(got, "ls -la") || !strings.Contains(got, "total 0") {
		t.Fatalf("expected tool-only input to be formatted, got: %s", got)
	}
	if utf8.RuneCountInString(got) > maxChars {
		t.Fatalf("length %d exceeds maxChars %d", utf8.RuneCountInString(got), maxChars)
	}
}

func TestBuildClassificationPrompt_EncryptedReasoningExcluded(t *testing.T) {
	inputJSON := `[
		{"type": "message", "role": "user", "content": "solve this"},
		{"type": "reasoning", "encrypted_content": "ENCRYPTED_SECRET_BLOB"},
		{"type": "reasoning", "summary": "Thought about step 1"}
	]`
	segs, err := ResponsesInputToSegments("instructions", json.RawMessage(inputJSON))
	if err != nil {
		t.Fatalf("ResponsesInputToSegments failed: %v", err)
	}

	for _, s := range segs {
		if strings.Contains(s.Text, "ENCRYPTED_SECRET_BLOB") {
			t.Fatalf("encrypted reasoning was not excluded: %+v", s)
		}
	}

	prompt := BuildClassificationPrompt(segs, 1000)
	if strings.Contains(prompt, "ENCRYPTED_SECRET_BLOB") {
		t.Fatalf("prompt contains encrypted reasoning: %s", prompt)
	}
	if !strings.Contains(prompt, "Thought about step 1") {
		t.Fatalf("prompt missing unencrypted reasoning summary: %s", prompt)
	}
}

func TestBuildClassificationPrompt_ChatToolCallsMapping(t *testing.T) {
	toolCallsJSON := `[{"type":"function","function":{"name":"weather","arguments":"{\"location\":\"Seoul\"}"}}]`
	var rawToolCalls interface{}
	json.Unmarshal([]byte(toolCallsJSON), &rawToolCalls)

	msgs := []model.ChatMessage{
		{Role: "user", Content: "What's the weather?"},
		{Role: "assistant", Content: "Let me check.", ToolCalls: rawToolCalls},
		{Role: "tool", Content: "{\"temp\":\"20C\"}"},
	}

	segs := ChatMessagesToSegments(msgs)
	if len(segs) != 4 {
		t.Fatalf("expected 4 segments, got %d", len(segs))
	}
	if segs[0].Label != "[User]" || segs[0].Tier != TierUser {
		t.Errorf("seg 0 mismatch: %+v", segs[0])
	}
	if segs[1].Label != "[Assistant]" || segs[1].Tier != TierAssistant {
		t.Errorf("seg 1 mismatch: %+v", segs[1])
	}
	if segs[2].Label != "[Tool call: weather]" || segs[2].Tier != TierTool {
		t.Errorf("seg 2 mismatch: %+v", segs[2])
	}
	if segs[3].Label != "[Tool result]" || segs[3].Tier != TierTool {
		t.Errorf("seg 3 mismatch: %+v", segs[3])
	}
}

func TestBuildClassificationPrompt_MultiByteRunesAtCutPoints(t *testing.T) {
	// Japanese and Korean characters (3 bytes per rune), emoji (4 bytes per rune)
	cjkText := strings.Repeat("こんにちは世界안녕하세요🚀", 200)
	segs := []Segment{
		{Tier: TierUser, Label: "[User]", Text: cjkText},
	}
	maxChars := 150
	got := BuildClassificationPrompt(segs, maxChars)

	if utf8.RuneCountInString(got) > maxChars {
		t.Fatalf("length %d exceeds maxChars %d", utf8.RuneCountInString(got), maxChars)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("result contains invalid UTF-8 string: %q", got)
	}
}

func TestBuildClassificationPrompt_IdenticalOutputOnRepeatedCalls(t *testing.T) {
	segs := []Segment{
		{Tier: TierSystem, Label: "[System]", Text: strings.Repeat("System ", 100)},
		{Tier: TierUser, Label: "[User]", Text: strings.Repeat("User1 ", 100)},
		{Tier: TierTool, Label: "[Tool call: bash]", Text: "echo hi"},
		{Tier: TierAssistant, Label: "[Assistant]", Text: "output"},
		{Tier: TierUser, Label: "[User]", Text: strings.Repeat("User2 ", 100)},
	}
	maxChars := 400
	first := BuildClassificationPrompt(segs, maxChars)
	for i := 0; i < 10; i++ {
		next := BuildClassificationPrompt(segs, maxChars)
		if next != first {
			t.Fatalf("nondeterministic prompt generation on iteration %d", i)
		}
	}
}

func TestBuildClassificationPrompt_OutputNeverExceedsMaxChars(t *testing.T) {
	testBudgets := []int{10, 20, 50, 100, 250, 500, 1000, 2000, 4000}
	segs := []Segment{
		{Tier: TierSystem, Label: "[System]", Text: strings.Repeat("SysPrompt ", 50)},
		{Tier: TierUser, Label: "[User]", Text: strings.Repeat("InitialUserGoal ", 80)},
		{Tier: TierTool, Label: "[Tool call: shell]", Text: strings.Repeat("rm -rf ", 30)},
		{Tier: TierAssistant, Label: "[Assistant]", Text: strings.Repeat("AssistantResp ", 40)},
		{Tier: TierUser, Label: "[User]", Text: strings.Repeat("RecentUserPrompt ", 60)},
	}

	for _, b := range testBudgets {
		res := BuildClassificationPrompt(segs, b)
		count := utf8.RuneCountInString(res)
		if count > b {
			t.Errorf("budget %d exceeded: got %d runes", b, count)
		}
	}
}
