package batch

import (
	"fmt"
	"strconv"
	"strings"
	"turbodm/internal/util"
)

const maxExpandedURLs = 5000

type wildcardMatch struct {
	start  int
	end    int
	values []string
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isASCIIAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func tryParseTokenAt(s string, pos int) (wildcardMatch, bool) {
	var out wildcardMatch
	if pos >= len(s) || s[pos] != '[' {
		return out, false
	}
	relClose := strings.IndexByte(s[pos+1:], ']')
	if relClose < 0 {
		return out, false
	}
	closeIdx := pos + 1 + relClose
	if closeIdx <= pos+3 {
		return out, false
	}
	inner := s[pos+1 : closeIdx]
	dash := strings.IndexByte(inner, '-')
	if dash <= 0 || dash+1 >= len(inner) {
		return out, false
	}

	left := inner[:dash]
	right := inner[dash+1:]
	stepStr := ""
	if colon := strings.IndexByte(right, ':'); colon >= 0 {
		stepStr = right[colon+1:]
		right = right[:colon]
		if stepStr == "" {
			return out, false
		}
	}

	if isAllDigits(left) && isAllDigits(right) && (stepStr == "" || isAllDigits(stepStr)) {
		start, _ := strconv.Atoi(left)
		end, _ := strconv.Atoi(right)
		step := 1
		if stepStr != "" {
			step, _ = strconv.Atoi(stepStr)
			if step < 1 {
				step = 1
			}
		}
		padWidth := 0
		if (len(left) > 1 && left[0] == '0') || (len(right) > 1 && right[0] == '0') {
			padWidth = len(left)
			if len(right) > padWidth {
				padWidth = len(right)
			}
		}

		formatNum := func(v int) string {
			if padWidth > 0 {
				return fmt.Sprintf("%0*d", padWidth, v)
			}
			return strconv.Itoa(v)
		}

		out.start = pos
		out.end = closeIdx + 1
		if start <= end {
			for v := start; v <= end && len(out.values) < maxExpandedURLs; v += step {
				out.values = append(out.values, formatNum(v))
			}
		} else {
			for v := start; v >= end && len(out.values) < maxExpandedURLs; v -= step {
				out.values = append(out.values, formatNum(v))
			}
		}
		return out, len(out.values) > 0
	}

	if stepStr == "" && len(left) == 1 && len(right) == 1 && isASCIIAlpha(left[0]) && isASCIIAlpha(right[0]) {
		lUpper := left[0] >= 'A' && left[0] <= 'Z'
		rUpper := right[0] >= 'A' && right[0] <= 'Z'
		if lUpper == rUpper {
			out.start = pos
			out.end = closeIdx + 1
			if left[0] <= right[0] {
				for c := left[0]; c <= right[0]; c++ {
					out.values = append(out.values, string(c))
				}
			} else {
				for c := left[0]; c >= right[0]; c-- {
					out.values = append(out.values, string(c))
				}
			}
			return out, len(out.values) > 0
		}
	}

	return out, false
}

func containsWildcard(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '[' {
			if _, ok := tryParseTokenAt(s, i); ok {
				return true
			}
		}
	}
	return false
}

func ExpandPattern(rawPattern string) []string {
	pattern := strings.TrimSpace(rawPattern)
	if pattern == "" {
		return nil
	}
	results := []string{pattern}

	for {
		var first wildcardMatch
		found := false
		for i := 0; i < len(results[0]); i++ {
			if results[0][i] == '[' {
				if m, ok := tryParseTokenAt(results[0], i); ok {
					first = m
					found = true
					break
				}
			}
		}
		if !found {
			break
		}

		token := results[0][first.start:first.end]
		next := make([]string, 0, len(results)*len(first.values))
		for _, cur := range results {
			idx := strings.Index(cur, token)
			if idx < 0 {
				next = append(next, cur)
				continue
			}
			for _, val := range first.values {
				next = append(next, cur[:idx]+val+cur[idx+len(token):])
				if len(next) >= maxExpandedURLs {
					break
				}
			}
			if len(next) >= maxExpandedURLs {
				break
			}
		}
		results = next
		if len(results) >= maxExpandedURLs {
			break
		}
	}

	seen := make(map[string]struct{}, len(results))
	dedup := make([]string, 0, len(results))
	for _, r := range results {
		if _, ok := seen[r]; !ok {
			seen[r] = struct{}{}
			dedup = append(dedup, r)
		}
	}
	return dedup
}

func ParseUrlList(rawText string) []string {
	var out []string
	seen := make(map[string]struct{})
	lines := strings.Split(strings.ReplaceAll(rawText, "\r\n", "\n"), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if containsWildcard(line) {
			for _, ex := range ExpandPattern(line) {
				if util.IsHTTPURL(ex) {
					if _, ok := seen[ex]; !ok {
						seen[ex] = struct{}{}
						out = append(out, ex)
					}
				}
			}
		} else if util.IsHTTPURL(line) {
			if _, ok := seen[line]; !ok {
				seen[line] = struct{}{}
				out = append(out, line)
			}
		}
	}
	return out
}
