package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestGIFAckIsAccepted(t *testing.T) {
	raw, err := os.ReadFile("testdata/gif_ack_raw.txt")
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if hasContentFrame(s) {
		t.Fatal("fixture should have no text content frame")
	}
	if !gifAccepted(toolImage, s) {
		t.Fatal("GIF ack on an image request must be treated as accepted")
	}
	if videoAccepted(toolImage, s) || gifAccepted(0, s) {
		t.Fatal("only image requests take the GIF path")
	}
	still := s + "\n[[\"wrb.fr\",null,\"[\\\"http://googleusercontent.com/image_generation_content/0\\\"]\"]]"
	if gifJobQueued(still) {
		t.Fatal("a still-image response is not a GIF job")
	}
}

func gifHistory(t *testing.T, turns ...[]interface{}) string {
	t.Helper()
	payload, _ := json.Marshal([]interface{}{turns})
	line, _ := json.Marshal([]interface{}{[]interface{}{"wrb.fr", "hNvQHb", string(payload)}})
	return ")]}'\n\n" + string(line) + "\n"
}

func gifTurn(rid, reply string, extra ...interface{}) []interface{} {
	cand := []interface{}{"rc_" + rid, []interface{}{reply}}
	cand = append(cand, extra...)
	return []interface{}{[]interface{}{"c_gif", rid}, nil, []interface{}{"prompt"},
		[]interface{}{[]interface{}{cand}}}
}

func withGIFStubs(t *testing.T, bodies []string, files map[string][]byte) *[]string {
	t.Helper()
	oldPoll, oldDL, oldInt := pollHistoryFn, downloadBytesFn, gifPollInterval
	t.Cleanup(func() { pollHistoryFn, downloadBytesFn, gifPollInterval = oldPoll, oldDL, oldInt })
	gifPollInterval = 0
	calls := 0
	pollHistoryFn = func(string, string, string, string, string, int) (string, error) {
		b := bodies[min(calls, len(bodies)-1)]
		calls++
		return b, nil
	}
	var fetched []string
	downloadBytesFn = func(u, _, _, _ string, _ int) (string, []byte, error) {
		fetched = append(fetched, u)
		for prefix, data := range files {
			if strings.HasPrefix(u, prefix) {
				return "image/gif", data, nil
			}
		}
		t.Errorf("unexpected download %s", u)
		return "", nil, os.ErrNotExist
	}
	return &fetched
}

func TestFetchGIFArtifacts(t *testing.T) {
	gif := append([]byte("GIF89a"), 1, 2, 3)
	const mine = "https://lh3.googleusercontent.com/gg/MINE"
	const other = "https://lh3.googleusercontent.com/gg/OTHER"
	const preview = "https://lh3.googleusercontent.com/gg/PREVIEW"
	const pb = "https://contribution.usercontent.google.com/download?c=THOUGHT"
	ready := gifTurn("r_mine", "Your GIF is ready!\n\nhttp://googleusercontent.com/generated_animated_image/1",
		[]interface{}{mine, preview, pb})
	generating := gifTurn("r_mine", "Generating GIF, this may take a few minutes", "video_generation")
	otherTurn := gifTurn("r_other", "http://googleusercontent.com/generated_animated_image/2", other)
	fetched := withGIFStubs(t,
		[]string{gifHistory(t, otherTurn, generating), gifHistory(t, otherTurn, ready)},
		map[string][]byte{mine: gif, preview: []byte("RIFF....WEBP"), other: gif})

	arts, err := fetchGIFArtifacts(context.Background(), "c_gif", "r_mine", "", "", "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(arts) != 1 || arts[0].Mime != "image/gif" || string(arts[0].Data) != string(gif) {
		t.Fatalf("artifacts = %+v", arts)
	}
	for _, u := range *fetched {
		if strings.HasPrefix(u, other) || strings.HasPrefix(u, pb) {
			t.Fatalf("downloaded %s, which is not this turn's GIF", u)
		}
	}
}

func TestFetchGIFArtifactsRefusal(t *testing.T) {
	withGIFStubs(t, []string{gifHistory(t, gifTurn("r_mine", "I can't make that GIF."))}, nil)
	_, err := fetchGIFArtifacts(context.Background(), "c_gif", "r_mine", "", "", "", "", 0)
	if err == nil || !strings.Contains(err.Error(), "I can't make that GIF.") {
		t.Fatalf("err = %v", err)
	}
}

func TestGIFModel(t *testing.T) {
	mc, ok := Models["gemini-gif"]
	if !ok || mc.Tool != toolImage || mc.ToolOption != toolOptionGIF {
		t.Fatalf("gemini-gif = %+v", mc)
	}
	if !modelNeedsLogin(mc) {
		t.Fatal("gemini-gif needs a signed-in cookie")
	}
	p := gifPrompt("a shiba inu rolling in snow")
	if !strings.Contains(p, "animated GIF") || !strings.HasSuffix(p, "a shiba inu rolling in snow") {
		t.Fatalf("gifPrompt = %q", p)
	}
}

func TestGIFModelCapabilityIsGIF(t *testing.T) {
	if got := modelCapability(Models["gemini-gif"]); got != "gif" {
		t.Fatalf("modelCapability(gemini-gif) = %q, want gif", got)
	}
	if got := modelCapability(Models["gemini-image"]); got != "image" {
		t.Fatalf("modelCapability(gemini-image) = %q, want image", got)
	}
}

func TestGIFBlockedByTempChat(t *testing.T) {
	raw, err := os.ReadFile("testdata/gif_ack_raw.txt")
	if err != nil {
		t.Fatal(err)
	}
	if gifBlockedByTempChat(toolImage, true, string(raw)) != errGIFTempChat {
		t.Fatal("GIF job under a temporary chat must fail fast")
	}
	if gifBlockedByTempChat(toolImage, false, string(raw)) != nil {
		t.Fatal("without a temporary chat the GIF can be fetched")
	}
	still := "[[\"wrb.fr\",null,\"[\\\"http://googleusercontent.com/image_generation_content/0\\\"]\"]]"
	if gifBlockedByTempChat(toolImage, true, still) != nil {
		t.Fatal("a still image under a temporary chat is fetched from the response as before")
	}
}

func TestMediaReplySurfacesGIFErrorEvenWithText(t *testing.T) {
	raw, err := os.ReadFile("testdata/gif_ack_raw.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, err = mediaReply(Models["gemini-image"], "Generating an animated GIF...", &StreamResult{
		Raw:      string(raw),
		MediaErr: errGIFTempChat,
	})
	if !errors.Is(err, errGIFTempChat) {
		t.Fatalf("mediaReply err = %v, want errGIFTempChat (must not return 200 preamble text)", err)
	}
}
