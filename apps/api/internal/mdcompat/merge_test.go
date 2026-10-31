package mdcompat

import (
	"strings"
	"testing"
)

func TestMerge3CleanCases(t *testing.T) {
	base := "1\n2\n3\n4\n5\n"
	cases := []struct{ name, ours, theirs, want string }{
		{"no changes", base, base, base},
		{"only ours", "1\nA\n3\n4\n5\n", base, "1\nA\n3\n4\n5\n"},
		{"only theirs", base, "1\n2\n3\n4\nB\n", "1\n2\n3\n4\nB\n"},
		{"different lines", "A\n2\n3\n4\n5\n", "1\n2\n3\n4\nB\n", "A\n2\n3\n4\nB\n"},
		{"same change", "1\nX\n3\n4\n5\n", "1\nX\n3\n4\n5\n", "1\nX\n3\n4\n5\n"},
		{"insert and delete", "0\n1\n2\n3\n4\n5\n", "1\n2\n4\n5\n", "0\n1\n2\n4\n5\n"},
		{"append and prepend", "0\n" + base, base + "6\n", "0\n1\n2\n3\n4\n5\n6\n"},
		{"both delete", "1\n2\n4\n5\n", "1\n2\n4\n5\n", "1\n2\n4\n5\n"},
	}
	for _, c := range cases {
		segments := Merge3(base, c.ours, c.theirs)
		if HasConflict(segments) {
			t.Errorf("%s: unexpected conflict: %+v", c.name, segments)
			continue
		}
		if got := JoinSegments(segments); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestMerge3Conflicts(t *testing.T) {
	segments := Merge3("1\n2\n3\n", "1\nmine\n3\n", "1\ntheirs\n3\n")
	if !HasConflict(segments) || len(segments) != 3 {
		t.Fatalf("segments: %+v", segments)
	}
	if segments[0].Text != "1\n" || segments[1].Ours != "mine\n" || segments[1].Theirs != "theirs\n" || segments[2].Text != "3\n" {
		t.Fatalf("segments: %+v", segments)
	}

	// 統合できた部分は衝突の外に残る
	segments = Merge3("a\nb\nc\nd\ne\n", "A\nb\nc\nmine\ne\n", "a\nb\nc\ntheirs\nE\n")
	var clean strings.Builder
	conflicts := 0
	for _, s := range segments {
		clean.WriteString(s.Text)
		if s.Conflict {
			conflicts++
		}
	}
	if !strings.Contains(clean.String(), "A\n") || conflicts != 1 {
		t.Fatalf("segments: %+v", segments)
	}

	// 片方が消し、もう片方が同じ行を変更
	if !HasConflict(Merge3("1\n2\n3\n", "1\n3\n", "1\nchanged\n3\n")) {
		t.Error("delete vs change must conflict")
	}
	// 同じ位置に別々の挿入
	if !HasConflict(Merge3("1\n2\n", "1\nA\n2\n", "1\nB\n2\n")) {
		t.Error("different inserts at the same place must conflict")
	}
	// 片方が全部消し、もう片方が変更
	if !HasConflict(Merge3("1\n", "", "2\n")) {
		t.Error("emptied vs changed must conflict")
	}
}

func TestMerge3Edges(t *testing.T) {
	// 空の元からの追加
	if got := JoinSegments(Merge3("", "new\n", "")); got != "new\n" {
		t.Errorf("empty base: %q", got)
	}
	// 末尾の改行の有無を失わない
	if got := JoinSegments(Merge3("a\nb", "A\nb", "a\nb")); got != "A\nb" {
		t.Errorf("no trailing newline: %q", got)
	}
	if got := JoinSegments(Merge3("a\nb\n", "a\nb", "a\nb\n")); got != "a\nb" {
		t.Errorf("removed trailing newline: %q", got)
	}
	// 上限を超える規模の変更は黙って統合せず衝突にする
	var big, other strings.Builder
	for i := 0; i < 3000; i++ {
		big.WriteString("x\n")
		other.WriteString("y\n")
	}
	if !HasConflict(Merge3(big.String(), other.String(), "z\n"+other.String())) {
		t.Error("oversized changes must conflict")
	}
}
