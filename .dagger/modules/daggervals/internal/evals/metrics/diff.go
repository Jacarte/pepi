package metrics

import (
	"regexp"
	"strconv"
	"strings"
)

// FileDiff is the added lines of one changed file of a unified diff.
type FileDiff struct {
	// Path is the new path of the file.
	Path string
	// Added maps a line number of the new file to the line's text (without the leading '+').
	Added map[int]string
}

// hunkHeader matches "@@ -old[,n] +new[,n] @@"; group 1 is the old count and group 2 the new start.
var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// ParseDiff reads a `git diff` unified diff. Deleted files and binary files are skipped:
// they have no added lines. Only the hunk bodies are read as content, so a line such as
// "--- a/x" inside a hunk is data, not a header.
func ParseDiff(diff string) []FileDiff {
	var files []FileDiff
	var current *FileDiff
	var newLine, oldLeft, newLeft int
	inHunk := false
	for _, line := range strings.Split(diff, "\n") {
		if inHunk {
			switch {
			case strings.HasPrefix(line, "+"):
				current.Added[newLine] = line[1:]
				newLine++
				newLeft--
			case strings.HasPrefix(line, "-"):
				oldLeft--
			case strings.HasPrefix(line, `\`):
			default:
				newLine++
				newLeft--
				oldLeft--
			}
			if oldLeft <= 0 && newLeft <= 0 {
				inHunk = false
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, "diff --git "):
			current = nil
		case strings.HasPrefix(line, "+++ "):
			path := strings.TrimPrefix(line[4:], "b/")
			if path == "/dev/null" {
				current = nil
				continue
			}
			files = append(files, FileDiff{Path: path, Added: map[int]string{}})
			current = &files[len(files)-1]
		case strings.HasPrefix(line, "@@ ") && current != nil:
			m := hunkHeader.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			oldLeft, newLeft = hunkLines(m[1]), hunkLines(m[3])
			newLine, _ = strconv.Atoi(m[2])
			inHunk = oldLeft > 0 || newLeft > 0
		}
	}
	return files
}

// hunkLines is the line count of a hunk header range; an omitted count is 1.
func hunkLines(count string) int {
	if count == "" {
		return 1
	}
	n, _ := strconv.Atoi(count)
	return n
}
