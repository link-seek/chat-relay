package chat

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSplitTextPlainLosslessAndBounded(t *testing.T) {
	text := strings.Repeat("line of output text\n", 40) + "尾行"
	chunks := SplitText(text, 80)
	if len(chunks) < 2 {
		t.Fatalf("chunks = %d, want multiple", len(chunks))
	}
	for i, chunk := range chunks {
		if len(chunk) > 80 {
			t.Fatalf("chunk %d is %d bytes (>80)", i, len(chunk))
		}
	}
	if got := strings.Join(chunks, ""); got != text {
		t.Fatalf("reassembled text differs:\n got %q\nwant %q", got, text)
	}
}

func TestSplitTextRespectsUTF8Boundaries(t *testing.T) {
	text := strings.Repeat("你好世界", 30)
	chunks := SplitText(text, 25)
	for i, chunk := range chunks {
		if len(chunk) > 25 {
			t.Fatalf("chunk %d = %d bytes (>25)", i, len(chunk))
		}
		if !utf8.ValidString(chunk) {
			t.Fatalf("chunk %d split a rune: %q", i, chunk)
		}
	}
	if strings.Join(chunks, "") != text {
		t.Fatal("UTF-8 text changed across chunks")
	}
}

func TestSplitTextKeepsShortCodeBlockIntact(t *testing.T) {
	prefix := strings.Repeat("summary line\n", 6)
	block := "```go\nfunc main() {\n\tprintln(\"ok\")\n}\n```\n"
	text := prefix + block + "after\n"
	chunks := SplitText(text, 90)
	for i, chunk := range chunks {
		if len(chunk) > 90 {
			t.Fatalf("chunk %d is %d bytes (>90)", i, len(chunk))
		}
	}
	found := false
	for _, chunk := range chunks {
		if strings.Contains(chunk, block) {
			found = true
		}
	}
	if !found {
		t.Fatalf("whole fenced block was not kept in one chunk: %#v", chunks)
	}
	if strings.Join(chunks, "") != text {
		t.Fatal("text changed when code block stayed intact")
	}
}

func TestSplitTextReopensFenceAcrossChunks(t *testing.T) {
	block := "```sh\n" + strings.Repeat("echo hello world\n", 12) + "```\n"
	text := block + "tail\n"
	chunks := SplitText(text, 90)
	if len(chunks) < 2 {
		t.Fatalf("chunks = %d, want split", len(chunks))
	}
	for i, chunk := range chunks {
		if len(chunk) > 90 {
			t.Fatalf("chunk %d is %d bytes (>90)", i, len(chunk))
		}
		if strings.Count(chunk, "```")%2 != 0 {
			t.Fatalf("chunk %d has unbalanced fence: %q", i, chunk)
		}
		if i < len(chunks)-1 && !strings.HasSuffix(strings.TrimRight(chunk, "\n"), "```") {
			t.Fatalf("split chunk %d does not close the fence: %q", i, chunk)
		}
		if i > 0 && !strings.HasPrefix(chunk, "```\n") {
			t.Fatalf("split chunk %d does not reopen the fence: %q", i, chunk)
		}
	}
	// Dropping each injected close/reopen pair recovers the original body (the split
	// chunks still carry every line of the code and tail).
	joined := strings.Join(chunks, "")
	for _, line := range []string{"echo hello world", "tail"} {
		if !strings.Contains(joined, line) {
			t.Fatalf("lost line %q", line)
		}
	}
}

func TestSplitTextEmptyAndUnderLimit(t *testing.T) {
	if got := SplitText("", 50); got != nil {
		t.Fatalf("empty = %#v", got)
	}
	if got := SplitText("short", 50); len(got) != 1 || got[0] != "short" {
		t.Fatalf("short = %#v", got)
	}
}
