package app

import (
	"encoding/json"
	"testing"
)

func TestChatMessageRejectsUnsupportedContentPart(t *testing.T) {
	var msg Message
	if err := json.Unmarshal([]byte(`{"role":"user","content":[{"type":"input_file","file_data":"data:text/plain;base64,aGk="}]}`), &msg); err == nil {
		t.Fatal("Chat message silently accepted a content part the IR cannot represent")
	}
}
