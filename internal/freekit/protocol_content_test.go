package freekit

import "testing"

func TestDecodeOpenAIChatRequestRejectsUnsupportedContentPart(t *testing.T) {
	raw := []byte(`{"model":"m","messages":[{"role":"user","content":[{"type":"input_file","file_data":"data:text/plain;base64,aGk="}]}]}`)
	if _, err := DecodeOpenAIChatRequest(raw); err == nil {
		t.Fatal("Chat request silently accepted a content part the IR cannot represent")
	}
}
