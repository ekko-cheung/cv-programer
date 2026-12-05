package history

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	urlPattern   = regexp.MustCompile(`^(https?|ftp|ssh|git)://\S+$`)
	gitAddress   = regexp.MustCompile(`^git@(?:[[:alnum:]_.-]+|\[[[:xdigit:]:]+\]):[^\s:]+$`)
	terminalLine = regexp.MustCompile(`(?m)^[ \t]*(?:go: (?:downloading|finding|extracting|updates to|module|build|test|cannot|no required module)\b|(?:npm (?:ERR!|WARN|notice)|remote: (?:Enumerating|Counting|Compressing)|Receiving objects:|Resolving deltas:)|(?:\$ |PS [^\r\n>]*>\s*)(?:go|git|npm|pnpm|yarn|cargo|python[23]?|pip[23]?|docker|kubectl|cd|ls)\b)`)
	codeKeywords = regexp.MustCompile(`\b(fn|let|const|var|def|class|import|from|return|function|public|private|struct|impl|interface|SELECT|INSERT|UPDATE|#include|package|async|await)\b`)
)

func ClassifyText(content string) string {
	text := strings.TrimSpace(content)
	if category := specialTextCategory(text); category != "" {
		return category
	}
	if len(text) < 8 {
		return "text"
	}

	symbols := 0
	for _, char := range text {
		if strings.ContainsRune("{};()=<>[]", char) {
			symbols++
		}
	}
	dense := float64(symbols)/float64(utf8.RuneCountInString(text)) > 0.04
	keywords := len(codeKeywords.FindAllStringIndex(text, 3))
	lines := strings.Split(text, "\n")
	indented := 0
	for _, line := range lines {
		if strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
			indented++
		}
	}

	score := 0
	if dense {
		score++
	}
	if keywords >= 1 {
		score++
	}
	if keywords >= 3 {
		score++
	}
	if len(lines) > 1 && indented*3 >= len(lines) {
		score++
	}
	if strings.ContainsRune(";{}", rune(text[len(text)-1])) {
		score++
	}
	if score >= 3 || len(lines) == 1 && dense && keywords >= 1 {
		return "code"
	}
	return "text"
}

func specialTextCategory(text string) string {
	if urlPattern.MatchString(text) || gitAddress.MatchString(text) {
		return "link"
	}
	if IsTerminalOutput(text) {
		return "code"
	}
	return ""
}

// IsTerminalOutput identifies recognizable command prompts and tool output.
func IsTerminalOutput(text string) bool { return terminalLine.MatchString(text) }
