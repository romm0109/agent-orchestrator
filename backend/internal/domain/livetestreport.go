package domain

import (
	"fmt"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// LiveTestReport is what a live tester submits. Orchestrator posts it, because
// the tester has no provider login.
type LiveTestReport struct {
	Summary   string            `json:"summary" description:"What was tested and the conclusion."`
	Tested    []string          `json:"tested,omitempty" description:"Each thing that was tested."`
	NotTested []string          `json:"notTested,omitempty" description:"Each thing that was not tested, and why."`
	Findings  []LiveTestFinding `json:"findings,omitempty" description:"Problems the pull request causes. Any finding requests changes."`
	// EnvironmentFailure says why the app could not be tested when the pull
	// request is not the cause. The review then fails and nothing is posted.
	EnvironmentFailure string `json:"environmentFailure,omitempty" description:"Why the app could not be tested, when the pull request is not the cause. Fails the review without posting."`
}

// LiveTestFinding is one problem a live tester saw.
type LiveTestFinding struct {
	Title    string   `json:"title" description:"The problem in one line."`
	Steps    []string `json:"steps" description:"Steps that show the problem."`
	Expected string   `json:"expected" description:"What should happen."`
	Actual   string   `json:"actual" description:"What happened."`
	Path     string   `json:"path,omitempty" description:"Changed file most likely to cause the problem."`
	Line     int      `json:"line,omitempty" description:"Line in that file's diff."`
	Side     string   `json:"side,omitempty" enum:"LEFT,RIGHT" description:"Diff side of the line. Defaults to RIGHT."`
}

// Validate rejects a report that leaves out what a review must say.
func (r LiveTestReport) Validate() error {
	if strings.TrimSpace(r.Summary) == "" {
		return errors.New("summary is required")
	}
	if strings.TrimSpace(r.EnvironmentFailure) != "" {
		if len(r.Findings) > 0 {
			return errors.New("environmentFailure cannot be combined with findings: a problem this pull request causes is a finding")
		}
		return nil
	}
	if len(r.Tested) == 0 {
		return errors.New("tested is required: list what you tested")
	}
	if r.NotTested == nil {
		return errors.New("notTested is required: list what you did not test, or use an empty list")
	}
	for i, finding := range r.Findings {
		if err := finding.validate(); err != nil {
			return errors.Errorf("findings[%d]: %w", i, err)
		}
	}
	return nil
}

func (f LiveTestFinding) validate() error {
	if strings.TrimSpace(f.Title) == "" || strings.TrimSpace(f.Expected) == "" || strings.TrimSpace(f.Actual) == "" || len(f.Steps) == 0 {
		return errors.New("title, steps, expected and actual are required")
	}
	if (f.Path == "") != (f.Line == 0) || f.Line < 0 {
		return errors.New("path and line go together")
	}
	if f.Side != "" && f.Side != "LEFT" && f.Side != "RIGHT" {
		return errors.New("side must be LEFT or RIGHT")
	}
	return nil
}

// Verdict requests changes when there is any finding.
func (r LiveTestReport) Verdict() ReviewVerdict {
	if len(r.Findings) > 0 {
		return VerdictChangesRequested
	}
	return VerdictApproved
}

// Markdown renders the review summary. Findings with a line are posted there
// in full and only named here.
func (r LiveTestReport) Markdown(targetSHA string) string {
	var b strings.Builder
	result := "no problems found"
	if len(r.Findings) > 0 {
		result = "changes needed"
	}
	fmt.Fprintf(&b, "**Live test of `%s`: %s**\n\n%s\n", targetSHA, result, strings.TrimSpace(r.Summary))
	if len(r.Findings) > 0 {
		b.WriteString("\n### Problems\n")
		for _, finding := range r.Findings {
			if finding.Path != "" {
				fmt.Fprintf(&b, "\n- %s (`%s`, line %d)", finding.Title, finding.Path, finding.Line)
				continue
			}
			fmt.Fprintf(&b, "\n%s\n", finding.Markdown())
		}
		b.WriteString("\n")
	}
	writeList(&b, "Tested", r.Tested)
	writeList(&b, "Not tested", r.NotTested)
	return b.String()
}

func writeList(b *strings.Builder, title string, items []string) {
	fmt.Fprintf(b, "\n### %s\n\n", title)
	if len(items) == 0 {
		b.WriteString("Nothing was left out.\n")
	}
	for _, item := range items {
		fmt.Fprintf(b, "- %s\n", item)
	}
}

// Markdown renders the finding as one review comment.
func (f LiveTestFinding) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**\n\nSteps:\n", f.Title)
	for i, step := range f.Steps {
		fmt.Fprintf(&b, "%d. %s\n", i+1, step)
	}
	fmt.Fprintf(&b, "\nExpected: %s\n\nActual: %s", f.Expected, f.Actual)
	return b.String()
}
