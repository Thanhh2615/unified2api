package engine

import (
	"fmt"
	"os"
	"sync"
	"unicode/utf8"

	"github.com/tiktoken-go/tokenizer"
)

// tiktoken o200k_base（GPT-4o 那套 BPE）。Gemini 的分词器网页端没给，拿 Gemma 3 的
// spiece.model 当近似，同一批文本 o200k ÷ Gemma：自然中文 1.12、中英混排 1.00、英文 0.93、
// Go 代码 0.88。cl100k 对中文是 1.56，按它定上下文上限，中文只能用到真实容量的三分之二。
//
// The codec is loaded once into memory (~5 MB); each Encode then costs
// microseconds. unified2api already depends on github.com/tiktoken-go/tokenizer,
// which embeds the o200k_base vocabulary (no runtime download), so the upstream
// github.com/pkoukk/tiktoken-go dependency and embedded gzip loader are dropped here.
var (
	tokenizerCodec tokenizer.Codec
	tokenizerOnce  sync.Once
	tokenizerOK    bool
)

func initTokenizer() {
	tokenizerOnce.Do(func() {
		enc, err := tokenizer.Get(tokenizer.O200kBase)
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
	n := 0
	for len(s) > 0 {
		cut := countChunkEnd(s, countChunkBytes)
		ids, _, err := tokenizerCodec.Encode(s[:cut])
		if err != nil {
			return len(s) / 4
		}
		n += len(ids)
		s = s[cut:]
	}
	return n
}

// countChunkBytes 是分块数 token 的块长。
//
// BPE 合并对一整段没有空白的长串是平方复杂度：实测 20 万个 "a" 要 15-24 秒，40 万个 "-"
// 超过一分钟，而 usage 每个请求都要把 prompt 数一遍。按 2KB 一块数，同样的输入不到一秒。
const countChunkBytes = 2048

// countChunkEnd 返回下一块的长度：尽量断在后半块里最后一个「非空白后面的空格」前面。
// 分词规则里空格归后面那个词，断在这里跟整段数的结果一样。换行不行：标点会把后面的换行
// 吞成同一段（"{\r\n" 是一段），断在换行前会多数一个。没有这种空格才在字符边界硬切，
// 每切一刀最多多数一两个 token。
func countChunkEnd(s string, max int) int {
	if len(s) <= max {
		return len(s)
	}
	for i := max; i > max/2; i-- {
		if s[i] == ' ' && !isCountSpace(s[i-1]) {
			return i
		}
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if cut == 0 { // 不是 UTF-8，没有字符边界可找
		cut = max
	}
	return cut
}

func isCountSpace(b byte) bool {
	return b == ' ' || b == '\n' || b == '\t' || b == '\r'
}
