package legacy

import "strings"

// codeSpans はフェンスコードブロックとインラインコードのバイト範囲を返す。
// コードの中にある旧記法は変換しない。
func codeSpans(text string) [][2]int {
	var spans [][2]int
	pos := 0
	fenceChar := byte(0)
	fenceLen := 0
	fenceStart := 0
	regionStart := 0

	for pos < len(text) {
		next := len(text)
		if i := strings.IndexByte(text[pos:], '\n'); i >= 0 {
			next = pos + i + 1
		}
		line := text[pos:next]
		trimmed := strings.TrimLeft(line, " ")
		indent := len(line) - len(trimmed)
		if fenceChar == 0 {
			if indent <= 3 && len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
				count := runLength(trimmed, trimmed[0])
				if count >= 3 && (trimmed[0] == '~' || !strings.Contains(trimmed[count:], "`")) {
					spans = append(spans, inlineCodeSpans(text, regionStart, pos)...)
					fenceChar, fenceLen, fenceStart = trimmed[0], count, pos
				}
			}
		} else if indent <= 3 {
			count := runLength(trimmed, fenceChar)
			if count >= fenceLen && strings.TrimSpace(trimmed[count:]) == "" {
				spans = append(spans, [2]int{fenceStart, next})
				fenceChar = 0
				regionStart = next
			}
		}
		pos = next
	}
	if fenceChar != 0 {
		// 閉じていないフェンスは文書末尾までコードとして扱う（CommonMark 準拠）
		spans = append(spans, [2]int{fenceStart, len(text)})
	} else {
		spans = append(spans, inlineCodeSpans(text, regionStart, len(text))...)
	}
	return spans
}

func runLength(s string, c byte) int {
	n := 0
	for n < len(s) && s[n] == c {
		n++
	}
	return n
}

func inlineCodeSpans(text string, start, end int) [][2]int {
	var spans [][2]int
	i := start
	for i < end {
		if text[i] != '`' {
			i++
			continue
		}
		n := i
		for n < end && text[n] == '`' {
			n++
		}
		runLen := n - i
		closeAt := -1
		j := n
		for j < end {
			if text[j] == '\n' && j+1 < end && text[j+1] == '\n' {
				break // 段落をまたぐコードスパンは存在しない
			}
			if text[j] != '`' {
				j++
				continue
			}
			k := j
			for k < end && text[k] == '`' {
				k++
			}
			if k-j == runLen {
				closeAt = k
				break
			}
			j = k
		}
		if closeAt >= 0 {
			spans = append(spans, [2]int{i, closeAt})
			i = closeAt
		} else {
			i = n
		}
	}
	return spans
}
