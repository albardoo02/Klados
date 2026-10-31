package mdcompat

import "strings"

// maxMergeCells は LCS の表の上限。超える規模の変更は安全側に倒して衝突として扱う。
const maxMergeCells = 4_000_000

// MergeSegment はマージ結果の一区間。Conflict が true なら Ours / Theirs から選ぶ必要がある。
type MergeSegment struct {
	Text     string `json:"text,omitempty"`
	Conflict bool   `json:"conflict,omitempty"`
	Ours     string `json:"ours,omitempty"`
	Theirs   string `json:"theirs,omitempty"`
}

// Merge3 は共通の元 base から分かれた ours と theirs を行単位で統合する（git の merge と同じ考え方）。
// 同じ箇所を別々の内容に変更している場合は Conflict の区間を含めて返す。
func Merge3(base, ours, theirs string) []MergeSegment {
	b, o, t := splitLines(base), splitLines(ours), splitLines(theirs)
	baseToOurs := matchLines(b, o)
	baseToTheirs := matchLines(b, t)

	var segments []MergeSegment
	emit := func(text string) {
		if text == "" {
			return
		}
		if n := len(segments); n > 0 && !segments[n-1].Conflict {
			segments[n-1].Text += text
			return
		}
		segments = append(segments, MergeSegment{Text: text})
	}

	bi, oi, ti := 0, 0, 0
	for {
		// 次に3者すべてで一致する行（同期点）を探す
		sync := bi
		for sync < len(b) && (baseToOurs[sync] < 0 || baseToTheirs[sync] < 0) {
			sync++
		}
		oEnd, tEnd := len(o), len(t)
		if sync < len(b) {
			oEnd, tEnd = baseToOurs[sync], baseToTheirs[sync]
		}

		baseChunk := strings.Join(b[bi:sync], "")
		oursChunk := strings.Join(o[oi:oEnd], "")
		theirsChunk := strings.Join(t[ti:tEnd], "")
		switch {
		case oursChunk == theirsChunk:
			emit(oursChunk)
		case oursChunk == baseChunk:
			emit(theirsChunk)
		case theirsChunk == baseChunk:
			emit(oursChunk)
		default:
			segments = append(segments, MergeSegment{Conflict: true, Ours: oursChunk, Theirs: theirsChunk})
		}

		if sync >= len(b) {
			return segments
		}
		emit(b[sync])
		bi, oi, ti = sync+1, oEnd+1, tEnd+1
	}
}

// HasConflict は区間に未解決の衝突が含まれるかを返す
func HasConflict(segments []MergeSegment) bool {
	for _, s := range segments {
		if s.Conflict {
			return true
		}
	}
	return false
}

// JoinSegments は衝突のない区間を連結する
func JoinSegments(segments []MergeSegment) string {
	var sb strings.Builder
	for _, s := range segments {
		sb.WriteString(s.Text)
	}
	return sb.String()
}

// splitLines は改行を保ったまま行に分割する（末尾の改行の有無も差分として扱える）
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// matchLines は a の各行に対応する b の行番号を返す（対応なしは -1）。対応は単調増加になる。
func matchLines(a, b []string) []int {
	match := make([]int, len(a))
	for i := range match {
		match[i] = -1
	}
	// 共通の先頭・末尾を除いて、LCS の計算量を減らす
	start := 0
	for start < len(a) && start < len(b) && a[start] == b[start] {
		match[start] = start
		start++
	}
	aEnd, bEnd := len(a), len(b)
	for aEnd > start && bEnd > start && a[aEnd-1] == b[bEnd-1] {
		aEnd--
		bEnd--
		match[aEnd] = bEnd
	}
	n, m := aEnd-start, bEnd-start
	if n == 0 || m == 0 || n*m > maxMergeCells {
		return match
	}

	table := make([]int32, (n+1)*(m+1))
	at := func(i, j int) int { return i*(m+1) + j }
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[start+i] == b[start+j] {
				table[at(i, j)] = table[at(i+1, j+1)] + 1
			} else if table[at(i+1, j)] >= table[at(i, j+1)] {
				table[at(i, j)] = table[at(i+1, j)]
			} else {
				table[at(i, j)] = table[at(i, j+1)]
			}
		}
	}
	for i, j := 0, 0; i < n && j < m; {
		switch {
		case a[start+i] == b[start+j]:
			match[start+i] = start + j
			i++
			j++
		case table[at(i+1, j)] >= table[at(i, j+1)]:
			i++
		default:
			j++
		}
	}
	return match
}
