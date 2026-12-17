package chat

import (
	"strings"
	"unicode/utf8"
)

// MaxTextBytes is the per-message text budget. The platform accepts text content up
// to 150 KB after JSON serialization; 60 KiB leaves ample room for escaping.
const MaxTextBytes = 60 << 10

// SplitText splits long text into chunks no larger than limit bytes, never cutting a
// UTF-8 rune. Splits prefer line boundaries. When a code fence spans a chunk boundary
// the chunk is closed and the next one reopens the same fence so every chunk renders.
// A fenced block that fits within limit is started on a fresh chunk instead of being
// broken. limit <= 0 uses MaxTextBytes.
func SplitText(text string, limit int) []string {
	if limit <= 0 {
		limit = MaxTextBytes
	}
	if text == "" {
		return nil
	}
	if len(text) <= limit {
		return []string{text}
	}

	lines := splitLines(text)
	var chunks []string
	var cur strings.Builder
	inFence := false
	fence := ""

	flush := func() {
		if cur.Len() == 0 {
			return
		}
		chunk := cur.String()
		if inFence {
			if !strings.HasSuffix(chunk, "\n") {
				chunk += "\n"
			}
			chunk += fence + "\n"
		}
		chunks = append(chunks, chunk)
		cur.Reset()
		if inFence {
			cur.WriteString(fence + "\n")
		}
	}

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		marker, isFence := lineFence(line)
		if isFence && inFence && sameFence(fence, marker) {
			// Closing fence: fit it without reserving another closing fence.
			if cur.Len() > 0 && cur.Len()+len(line) > limit {
				flush()
			}
			cur.WriteString(line)
			inFence = false
			fence = ""
			continue
		}
		if isFence && !inFence {
			// If the whole block fits, start it on a fresh chunk so it stays intact.
			blockLen, closed := fencedBlockLen(lines[i:], marker)
			if closed && blockLen <= limit && cur.Len() > 0 {
				flush()
			}
		}

		overhead := func() int {
			if inFence {
				return len(fence) + 2
			}
			return 0
		}
		if cur.Len() > 0 && cur.Len()+len(line)+overhead() > limit {
			flush()
		}

		if len(line)+overhead() <= limit-cur.Len() {
			cur.WriteString(line)
		} else {
			// A single line longer than the budget: split it on rune boundaries.
			remaining := line
			for remaining != "" {
				overheadLen := overhead()
				avail := limit - cur.Len() - overheadLen
				if avail <= 0 {
					flush()
					continue
				}
				if avail <= len(fence)+1 && inFence {
					// Must be able to hold a reopened fence plus the reserved close.
					flush()
					continue
				}
				piece := runePrefix(remaining, avail)
				if piece == "" {
					flush()
					continue
				}
				cur.WriteString(piece)
				remaining = remaining[len(piece):]
				if remaining != "" {
					flush()
				}
			}
		}

		if isFence && !inFence {
			inFence = true
			fence = marker
		}
	}
	flush()
	return chunks
}

// splitLines keeps each line's trailing newline so concatenating untouched chunks is
// lossless.
func splitLines(text string) []string {
	var lines []string
	start := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			lines = append(lines, text[start:i+1])
			start = i + 1
		}
	}
	if start < len(text) {
		lines = append(lines, text[start:])
	}
	return lines
}

// lineFence reports the fence marker when the line starts a fenced code block (up to
// three leading spaces followed by at least three backticks or tildes).
func lineFence(line string) (string, bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 {
		return "", false
	}
	for _, ch := range []byte{'`', '~'} {
		n := 0
		for n < len(trimmed) && trimmed[n] == ch {
			n++
		}
		if n >= 3 {
			return trimmed[:n], true
		}
	}
	return "", false
}

func sameFence(open, close string) bool {
	return open != "" && close != "" && open[0] == close[0] && len(close) >= len(open)
}

func fencedBlockLen(lines []string, marker string) (int, bool) {
	total := len(lines[0])
	for _, line := range lines[1:] {
		total += len(line)
		if closeMarker, ok := lineFence(line); ok && sameFence(marker, closeMarker) {
			return total, true
		}
	}
	return total, false
}

func runePrefix(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}
