package webtools

import (
	"bytes"
	"html"
	"regexp"
	"strings"
)

var (
	htmlDropBlocks = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script\s*>|<style\b[^>]*>.*?</style\s*>|<noscript\b[^>]*>.*?</noscript\s*>|<template\b[^>]*>.*?</template\s*>|<svg\b[^>]*>.*?</svg\s*>`)
	htmlBreakTags  = regexp.MustCompile(`(?i)</?(p|div|br|li|tr|h[1-6]|section|article|header|footer|blockquote|pre)\b[^>]*>`)
	htmlAnyTag     = regexp.MustCompile(`(?s)<[^>]*>`)
	htmlTitleTag   = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title\s*>`)
	htmlSpaceRun   = regexp.MustCompile(`[ \t\f\v\x{00A0}]+`)
	htmlBlankRun   = regexp.MustCompile(`\n{3,}`)
)

// extractHTML strips a document down to a title and readable text without
// pulling in an HTML parser dependency.
func extractHTML(body []byte) (title, text string) {
	raw := string(body)
	if match := htmlTitleTag.FindStringSubmatch(raw); len(match) == 2 {
		title = cleanInline(html.UnescapeString(match[1]))
	}

	cleaned := htmlDropBlocks.ReplaceAllString(raw, " ")
	cleaned = htmlBreakTags.ReplaceAllString(cleaned, "\n")
	cleaned = htmlAnyTag.ReplaceAllString(cleaned, " ")
	cleaned = html.UnescapeString(cleaned)

	lines := make([]string, 0, 128)
	for _, line := range strings.Split(cleaned, "\n") {
		if trimmed := cleanInline(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	if len(lines) == 0 {
		return title, ""
	}
	if title == "" {
		title = truncateRunes(lines[0], 120)
	}
	return title, htmlBlankRun.ReplaceAllString(strings.Join(lines, "\n"), "\n\n")
}

func cleanInline(value string) string {
	return strings.TrimSpace(htmlSpaceRun.ReplaceAllString(value, " "))
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}

func looksLikeHTML(body []byte) bool {
	head := body
	if len(head) > 2048 {
		head = head[:2048]
	}
	lower := bytes.ToLower(head)
	return bytes.Contains(lower, []byte("<html")) || bytes.Contains(lower, []byte("<!doctype html")) ||
		bytes.Contains(lower, []byte("<body")) || bytes.Contains(lower, []byte("<p>"))
}
