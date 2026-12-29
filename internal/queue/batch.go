package queue

import (
	"regexp"
	"slices"
	"strings"
)

// Submission is one reviewed change, waiting to land.
type Submission struct {
	ID       string
	SHA      string
	Project  string
	Paths    []string
	Priority int // 0 is most urgent, 1 is ordinary
}

// Touches reports whether any path matches any glob. `*` crosses directories here, so `internal/*`
// covers everything under internal.
func Touches(paths, globs []string) bool {
	for _, glob := range globs {
		parts := strings.Split(glob, "*")
		for i, part := range parts {
			parts[i] = regexp.QuoteMeta(part)
		}
		if slices.ContainsFunc(paths, regexp.MustCompile("^"+strings.Join(parts, "(?s:.*)")+"$").MatchString) {
			return true
		}
	}
	return false
}

// Plan picks the next batch: most urgent first, and oldest first within a priority.
//
// A core change lands alone: when it breaks something there is nobody else to suspect. It is never
// skipped over, so a stream of small changes cannot starve it.
func Plan(waiting []Submission, core []string, maxBatch int) []Submission {
	ordered := slices.Clone(waiting)
	slices.SortStableFunc(ordered, func(a, b Submission) int { return a.Priority - b.Priority })
	var batch []Submission
	for _, submission := range ordered {
		if Touches(submission.Paths, core) {
			if len(batch) == 0 {
				return []Submission{submission}
			}
			return batch
		}
		batch = append(batch, submission)
		if len(batch) == maxBatch {
			break
		}
	}
	return batch
}
