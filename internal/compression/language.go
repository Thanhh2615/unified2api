package compression

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// SupportedCompressionLanguages returns all language packs supported by Caveman and Output Styles.
func SupportedCompressionLanguages() []string {
	return []string{"en", "vi"}
}

var unaccentedVietnameseCues = map[string]struct{}{
	"khong":  {},
	"duoc":   {},
	"nhung":  {},
	"trong":  {},
	"nguoi":  {},
	"chung":  {},
	"nhieu":  {},
	"chao":   {},
	"giup":   {},
	"kiem":   {},
	"viec":   {},
	"phai":   {},
	"trinh":  {},
	"thay":   {},
	"muon":   {},
	"khac":   {},
	"truoc":  {},
	"chua":   {},
	"dang":   {},
	"nhien":  {},
	"chinh":  {},
	"quyen":  {},
	"duoi":   {},
	"tren":   {},
	"giua":   {},
	"hoac":   {},
	"cung":   {},
	"thoi":   {},
	"gian":   {},
	"cach":   {},
	"phan":   {},
	"nhanh":  {},
	"khai":   {},
	"chuyen": {},
	"thuc":   {},
	"hien":   {},
	"dieu":   {},
	"kien":   {},
	"ngay":   {},
	"luon":   {},
	"minh":   {},
	"nho":    {},
	"vui":    {},
	"loi":    {},
	"sua":    {},
	"viet":   {},
	"giai":   {},
	"thich":  {},
	"xem":    {},
	"cua":    {},
	"nay":    {},
	"nhu":    {},
	"xin":    {},
}

// DetectLanguage classifies text as "vi" or "en" in pure O(N) Unicode rune scanning.
// Opaque preservation/risk sentinels (\x00...\x00) are skipped cleanly when present.
func DetectLanguage(text string) string {
	if text == "" {
		return "en"
	}

	totalWords := 0
	viExclusiveWords := 0
	viDiacriticWords := 0
	unaccentedCues := 0

	var wordBuf strings.Builder
	hasLetter := false
	hasViExclusive := false
	hasViDiacritic := false
	marksOnCurrentBase := 0

	flushWord := func() {
		if wordBuf.Len() == 0 {
			return
		}
		if hasLetter {
			totalWords++
			if hasViExclusive {
				viExclusiveWords++
				viDiacriticWords++
			} else if hasViDiacritic {
				viDiacriticWords++
			} else if _, ok := unaccentedVietnameseCues[wordBuf.String()]; ok {
				unaccentedCues++
			}
		}
		wordBuf.Reset()
		hasLetter = false
		hasViExclusive = false
		hasViDiacritic = false
		marksOnCurrentBase = 0
	}

	for i := 0; i < len(text); {
		if text[i] == '\x00' {
			if end := skipSentinelSpan(text, i); end > i {
				flushWord()
				i = end
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		i += size

		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			if unicode.IsLetter(r) {
				hasLetter = true
			}
			marksOnCurrentBase = 0
			lr := unicode.ToLower(r)
			if isVietnameseExclusiveRune(lr) {
				hasViExclusive = true
				hasViDiacritic = true
			} else if isVietnameseSharedDiacriticRune(lr) {
				hasViDiacritic = true
			}
			wordBuf.WriteRune(lr)
			continue
		}
		if wordBuf.Len() > 0 && unicode.IsMark(r) {
			if isVietnameseExclusiveCombiningMark(r) {
				hasViExclusive = true
				hasViDiacritic = true
				marksOnCurrentBase++
			} else if isVietnameseSharedCombiningMark(r) {
				hasViDiacritic = true
				marksOnCurrentBase++
				if marksOnCurrentBase >= 2 {
					hasViExclusive = true
				}
			}
			wordBuf.WriteRune(r)
			continue
		}
		flushWord()
	}
	flushWord()

	if totalWords == 0 {
		return "en"
	}
	if viExclusiveWords >= 2 {
		return "vi"
	}
	if viExclusiveWords >= 1 && (viDiacriticWords >= 2 || viDiacriticWords*100 >= totalWords*15 || unaccentedCues >= 1) {
		return "vi"
	}
	if viDiacriticWords >= 2 && (viDiacriticWords*100 >= totalWords*30 || unaccentedCues >= 1) {
		return "vi"
	}
	if totalWords >= 4 && unaccentedCues >= 3 && unaccentedCues*100 >= totalWords*20 {
		return "vi"
	}
	return "en"
}

func skipSentinelSpan(text string, start int) int {
	prefixLen := 0
	switch {
	case strings.HasPrefix(text[start:], preserveSentinelPrefix):
		prefixLen = len(preserveSentinelPrefix)
	case strings.HasPrefix(text[start:], riskSentinelPrefix):
		prefixLen = len(riskSentinelPrefix)
	default:
		return start
	}
	endRel := strings.IndexByte(text[start+prefixLen:], '\x00')
	if endRel == -1 {
		return start
	}
	return start + prefixLen + endRel + 1
}

func isVietnameseExclusiveCombiningMark(r rune) bool {
	switch r {
	case 0x0306, 0x0309, 0x031B, 0x0323: // breve, hook above, horn, dot below
		return true
	default:
		return false
	}
}

func isVietnameseSharedCombiningMark(r rune) bool {
	switch r {
	case 0x0300, 0x0301, 0x0302, 0x0303: // grave, acute, circumflex, tilde
		return true
	default:
		return false
	}
}

// isVietnameseExclusiveRune reports runes specific to Vietnamese orthography
// (ă, đ, ơ, ư, hook-above, underdot, and double-diacritic vowels) that do not
// occur in common Western-Latin loanwords such as "café" or "résumé".
func isVietnameseExclusiveRune(r rune) bool {
	switch r {
	case 'ă', 'đ', 'ơ', 'ư',
		'ả', 'ạ',
		'ằ', 'ắ', 'ẳ', 'ẵ', 'ặ',
		'ầ', 'ấ', 'ẩ', 'ẫ', 'ậ',
		'ẻ', 'ẹ',
		'ề', 'ế', 'ể', 'ễ', 'ệ',
		'ỉ', 'ĩ', 'ị',
		'ỏ', 'ọ',
		'ồ', 'ố', 'ổ', 'ỗ', 'ộ',
		'ờ', 'ớ', 'ở', 'ỡ', 'ợ',
		'ủ', 'ũ', 'ụ',
		'ừ', 'ứ', 'ử', 'ữ', 'ự',
		'ỳ', 'ý', 'ỷ', 'ỹ', 'ỵ':
		return true
	default:
		return false
	}
}

// isVietnameseSharedDiacriticRune reports accented Latin vowels that appear in
// Vietnamese as well as Western-Latin loanwords (e.g. café, résumé, rôle).
func isVietnameseSharedDiacriticRune(r rune) bool {
	switch r {
	case 'â', 'ê', 'ô',
		'à', 'á', 'ã',
		'è', 'é', 'ẽ',
		'ì', 'í',
		'ò', 'ó', 'õ',
		'ù', 'ú':
		return true
	default:
		return false
	}
}
