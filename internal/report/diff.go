package report

import "strings"

// DiffLine is one line in a unified line-by-line diff.
type DiffLine struct {
	Kind string // "same", "add", "del"
	Text string
}

// TextDiff holds a line-by-line diff and its added/removed counts.
type TextDiff struct {
	Lines   []DiffLine
	Added   int
	Removed int
}

// DiffLines computes an LCS line-by-line diff between base and cand.
func DiffLines(base, cand string) TextDiff {
	a := splitLines(base)
	b := splitLines(cand)
	m, n := len(a), len(b)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var out TextDiff
	i, j := 0, 0
	for i < m && j < n {
		switch {
		case a[i] == b[j]:
			out.Lines = append(out.Lines, DiffLine{Kind: "same", Text: a[i]})
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			out.Lines = append(out.Lines, DiffLine{Kind: "del", Text: a[i]})
			out.Removed++
			i++
		default:
			out.Lines = append(out.Lines, DiffLine{Kind: "add", Text: b[j]})
			out.Added++
			j++
		}
	}
	for ; i < m; i++ {
		out.Lines = append(out.Lines, DiffLine{Kind: "del", Text: a[i]})
		out.Removed++
	}
	for ; j < n; j++ {
		out.Lines = append(out.Lines, DiffLine{Kind: "add", Text: b[j]})
		out.Added++
	}
	return out
}

func splitLines(s string) []string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
