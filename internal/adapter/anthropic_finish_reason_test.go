package adapter

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAnthropicTransformResponseFinishReason(t *testing.T) {
	ad := &AnthropicAdapter{BaseURL: "https://api.anthropic.com/v1", APIKey: "test"}
	cases := []struct {
		stopReason string
		want       string
	}{
		{"end_turn", "stop"},
		{"max_tokens", "length"},
		{"stop_sequence", "stop"},
		{"tool_use", "tool_calls"},
		{"refusal", "content_filter"},
		{"", "stop"},
	}
	for _, tc := range cases {
		body := fmt.Sprintf(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","content":[{"type":"text","text":"hi"}],"stop_reason":%q,"usage":{"input_tokens":1,"output_tokens":2}}`, tc.stopReason)
		resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
		chatResp, err := ad.TransformResponse(resp)
		if err != nil {
			t.Fatalf("stop_reason %q: TransformResponse failed: %v", tc.stopReason, err)
		}
		if got := chatResp.Choices[0].FinishReason; got != tc.want {
			t.Errorf("stop_reason %q: expected finish_reason %q, got %q", tc.stopReason, tc.want, got)
		}
	}
}

func TestAnthropicHandleStreamFinishReason(t *testing.T) {
	ad := &AnthropicAdapter{BaseURL: "https://api.anthropic.com/v1", APIKey: "test"}
	stream := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_1","model":"claude-test"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"max_tokens","stop_sequence":null},"usage":{"output_tokens":10}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(stream))}
	rec := httptest.NewRecorder()
	if err := ad.HandleStream(context.Background(), resp, rec); err != nil {
		t.Fatalf("HandleStream failed: %v", err)
	}
	out := rec.Body.String()
	if !strings.Contains(out, `"finish_reason":"length"`) {
		t.Errorf("expected streaming finish_reason length for max_tokens, got: %s", out)
	}
	if strings.Contains(out, `"finish_reason":"stop"`) {
		t.Errorf("truncated stream must not report finish_reason stop, got: %s", out)
	}
}
