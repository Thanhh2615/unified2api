package engine

import (
	"fmt"
	"os"
	"sync"

	"github.com/tiktoken-go/tokenizer"
)

// cl100k_base — GPT-4 BPE. Google never published Gemini's real tokenizer, but
// BPE rules are close enough that this is far more accurate than chars/4 for
// mixed English/Chinese text (measured within ±20% for Chinese).
//
// The codec is loaded once into memory (~5 MB); each Encode then costs
// microseconds. unified2api already depends on github.com/tiktoken-go/tokenizer,
// so the upstream github.com/pkoukk/tiktoken-go dependency is dropped here.
var (
	tokenizerCodec tokenizer.Codec
	tokenizerOnce  sync.Once
	tokenizerOK    bool
)

func initTokenizer() {
	tokenizerOnce.Do(func() {
		enc, err := tokenizer.Get(tokenizer.Cl100kBase)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[tokenizer] init failed (will fall back to chars/4): %v\n", err)
			return
		}
		tokenizerCodec = enc
		tokenizerOK = true
	})
}

// countTokens returns the approximate token count of s.
// Falls back to a chars/4 estimate when the codec failed to load.
func countTokens(s string) int {
	if !tokenizerOK || tokenizerCodec == nil {
		return len(s) / 4
	}
	ids, _, err := tokenizerCodec.Encode(s)
	if err != nil {
		return len(s) / 4
	}
	return len(ids)
}
