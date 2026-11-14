package model

import (
	"encoding/json"
	"testing"
)

func TestChatMessageUnmarshalStringContent(t *testing.T) {
	data := []byte(`{"role":"user","content":"Hello world"}`)
	var msg ChatMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		t.Fatalf("Failed to unmarshal string content: %v", err)
	}

	if msg.Role != "user" || msg.Content != "Hello world" {
		t.Errorf("Unexpected message: %+v", msg)
	}
}

func TestChatMessageUnmarshalArrayContent(t *testing.T) {
	data := []byte(`{
		"role":"user",
		"content":[
			{"type":"text","text":"Please fix this bug"},
			{"type":"text","text":"Here is additional context"}
		]
	}`)
	var msg ChatMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		t.Fatalf("Failed to unmarshal array content: %v", err)
	}

	expected := "Please fix this bug\nHere is additional context"
	if msg.Role != "user" || msg.Content != expected {
		t.Errorf("Expected content %q, got %q", expected, msg.Content)
	}
}

func TestChatMessageRoundTripPreservesToolCallIDAndMultimodalContent(t *testing.T) {
	toolData := []byte(`{"role":"tool","tool_call_id":"call_abc123","content":"42"}`)
	var toolMsg ChatMessage
	if err := json.Unmarshal(toolData, &toolMsg); err != nil {
		t.Fatalf("Failed to unmarshal tool message: %v", err)
	}
	if toolMsg.ToolCallID != "call_abc123" {
		t.Errorf("Expected ToolCallID 'call_abc123', got %q", toolMsg.ToolCallID)
	}
	marshaledTool, err := json.Marshal(toolMsg)
	if err != nil {
		t.Fatalf("Failed to marshal tool message: %v", err)
	}
	var roundTrippedTool map[string]interface{}
	_ = json.Unmarshal(marshaledTool, &roundTrippedTool)
	if roundTrippedTool["tool_call_id"] != "call_abc123" {
		t.Errorf("Expected round-tripped tool_call_id 'call_abc123', got %v", roundTrippedTool["tool_call_id"])
	}

	multimodalData := []byte(`{
		"role":"user",
		"content":[
			{"type":"text","text":"What is in this image?"},
			{"type":"image_url","image_url":{"url":"https://example.com/cat.png"}}
		]
	}`)
	var mmMsg ChatMessage
	if err := json.Unmarshal(multimodalData, &mmMsg); err != nil {
		t.Fatalf("Failed to unmarshal multimodal message: %v", err)
	}
	if mmMsg.Content != "What is in this image?" {
		t.Errorf("Expected text Content 'What is in this image?', got %q", mmMsg.Content)
	}
	marshaledMM, err := json.Marshal(mmMsg)
	if err != nil {
		t.Fatalf("Failed to marshal multimodal message: %v", err)
	}
	var roundTrippedMM struct {
		Content []map[string]interface{} `json:"content"`
	}
	if err := json.Unmarshal(marshaledMM, &roundTrippedMM); err != nil {
		t.Fatalf("Expected marshaled multimodal content to remain a JSON array: %v", err)
	}
	if len(roundTrippedMM.Content) != 2 || roundTrippedMM.Content[1]["type"] != "image_url" {
		t.Errorf("Expected image_url part to be preserved on re-marshal, got: %+v", roundTrippedMM.Content)
	}
}
