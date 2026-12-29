package domain

import (
	"net/url"
	"strings"
	"time"
)

// LocalReviewProvider is the provider of a review target that is not a pull
// request: a worker's changes that are only on this computer.
const LocalReviewProvider = "local"

const localReviewPrefix = "pullcrew-local://"

// DefaultReviewLimit is how many local reviews in a row may ask for changes
// before the person decides what happens next.
const DefaultReviewLimit = 3

// ReviewLocation says where a project's reviews happen.
type ReviewLocation string

// Review locations. An empty one means local.
const (
	ReviewOnComputer    ReviewLocation = "local"
	ReviewOnPullRequest ReviewLocation = "pull_request"
)

// ReviewsLocally reports whether reviews read a worker's local changes and stay in PullCrew.
func (c ProjectConfig) ReviewsLocally() bool { return c.ReviewLocation != ReviewOnPullRequest }

// ReviewLimitOrDefault is how many local reviews in a row may ask for changes.
func (c ProjectConfig) ReviewLimitOrDefault() int {
	if c.ReviewLimit > 0 {
		return c.ReviewLimit
	}
	return DefaultReviewLimit
}

// LocalChange is one repository's changes, as reviewers read them: a commit
// that holds the uncommitted work too and is on no branch.
type LocalChange struct {
	SessionID SessionID
	// Repo is the workspace repository's name; a single repository uses RootWorkspaceRepoName.
	Repo string
	// Folder is the repository's folder inside the worker's workspace, or empty.
	Folder string
	// HeadSHA is the snapshot commit. TreeSHA names its files.
	HeadSHA string
	TreeSHA string
	BaseSHA string
	// CommitSHA is the branch's own newest commit. Committed means it holds everything the snapshot does.
	CommitSHA  string
	Committed  bool
	Branch     string
	CapturedAt time.Time
}

// URL identifies the change where reviews use a pull request's address.
func (c LocalChange) URL() string {
	return localReviewPrefix + url.PathEscape(string(c.SessionID)) + "/" + url.PathEscape(c.Repo)
}

// PullRequest presents the change to the review engine as the thing to review.
func (c LocalChange) PullRequest() PullRequest {
	return PullRequest{
		URL: c.URL(), SessionID: c.SessionID, Provider: LocalReviewProvider, Repo: c.Repo, Title: c.Title(),
		SourceBranch: c.Branch, HeadSHA: c.HeadSHA, BaseSHA: c.BaseSHA, UpdatedAt: c.CapturedAt, ObservedAt: c.CapturedAt,
	}
}

// Title names the change for a person.
func (c LocalChange) Title() string {
	if c.Repo == RootWorkspaceRepoName {
		return "Changes on this computer"
	}
	return c.Repo
}

// ParseLocalReviewURL reads the worker and repository back from LocalChange.URL.
func ParseLocalReviewURL(raw string) (SessionID, string, bool) {
	rest, ok := strings.CutPrefix(raw, localReviewPrefix)
	if !ok {
		return "", "", false
	}
	session, repo, ok := strings.Cut(rest, "/")
	if !ok {
		return "", "", false
	}
	id, idErr := url.PathUnescape(session)
	name, nameErr := url.PathUnescape(repo)
	return SessionID(id), name, idErr == nil && nameErr == nil && id != "" && name != ""
}

// IsLocalReview reports whether a review target is local changes, not a pull request.
func IsLocalReview(prURL string) bool { return strings.HasPrefix(prURL, localReviewPrefix) }

// LocalReviewProgress is what PullCrew remembers of a worker's local reviews.
type LocalReviewProgress struct {
	SessionID SessionID
	// Fixes counts the reviews in a row whose comments went to the worker.
	Fixes int
	// Granted allows one more review than the limit.
	Granted bool
	// StuckAt is when the limit was reached and the person was asked.
	StuckAt time.Time
	// StuckOn, ApprovedOn and PublishedOn name the changes the state is about (LocalChangesKey).
	StuckOn     string
	ApprovedOn  string
	PublishedOn string
}

// LocalChangesKey names a worker's changes across its repositories.
func LocalChangesKey(changes []LocalChange) string {
	var key strings.Builder
	for _, change := range changes {
		key.WriteString(change.Repo + "\x00" + change.HeadSHA + "\x00")
	}
	return key.String()
}

// LocalReviewState is where a worker's local reviews stand.
type LocalReviewState string

// Local review states.
const (
	LocalReviewNoChanges        LocalReviewState = "no_changes"
	LocalReviewNotReviewed      LocalReviewState = "not_reviewed"
	LocalReviewReviewing        LocalReviewState = "reviewing"
	LocalReviewChangesRequested LocalReviewState = "changes_requested"
	LocalReviewIncomplete       LocalReviewState = "incomplete"
	LocalReviewStuck            LocalReviewState = "stuck"
	LocalReviewApproved         LocalReviewState = "approved"
)

// LocalReview is a worker's local review as clients show it.
type LocalReview struct {
	State LocalReviewState `json:"state" enum:"no_changes,not_reviewed,reviewing,changes_requested,incomplete,stuck,approved"`
	// Round numbers the review that runs now or ran last, from 1; 0 before the first.
	Round int `json:"round"`
	Limit int `json:"limit"`
	// OpensPullRequest means the worker opens or updates the pull request by itself once the reviewers approve.
	OpensPullRequest bool `json:"opensPullRequest"`
	// Publishing means the worker was told to publish exactly these changes and has not done it yet.
	Publishing bool                `json:"publishing"`
	Changes    []LocalReviewedRepo `json:"changes"`
	// Comments are the reviewers' comments, newest review first.
	Comments []LocalReviewComment `json:"comments"`
}

// LocalReviewCommentState is what became of a reviewer's comment.
type LocalReviewCommentState string

// Local review comment states. Changed means the code moved on and the reviewer
// has not checked it again yet. Earlier means the same reviewer asked for other
// changes since.
const (
	LocalCommentNotSent LocalReviewCommentState = "not_sent"
	LocalCommentSent    LocalReviewCommentState = "sent"
	LocalCommentChanged LocalReviewCommentState = "changed"
	LocalCommentEarlier LocalReviewCommentState = "earlier"
	LocalCommentFixed   LocalReviewCommentState = "fixed"
)

// LocalReviewComment is one reviewer comment, placed on the changes as they are now.
type LocalReviewComment struct {
	ID    string `json:"id"`
	RunID string `json:"runId"`
	// Review numbers the worker's reviews from 1.
	Review       int             `json:"review"`
	URL          string          `json:"url"`
	Harness      ReviewerHarness `json:"harness"`
	ReviewerName string          `json:"reviewerName,omitempty"`
	// Path is empty for a comment about the changes as a whole.
	Path string `json:"path,omitempty"`
	// Line is 0 when the comment's line is not in the changes any more.
	Line  int                     `json:"line,omitempty"`
	Side  string                  `json:"side,omitempty" enum:",LEFT,RIGHT"`
	Body  string                  `json:"body"`
	State LocalReviewCommentState `json:"state" enum:"not_sent,sent,changed,earlier,fixed"`
}

// LocalReviewedRepo is one repository of a LocalReview.
type LocalReviewedRepo struct {
	// URL is the prUrl of this repository's reviews, runs and rounds.
	URL string `json:"url"`
	// Folder is the repository's folder in the workspace, empty for a single repository.
	Folder  string `json:"folder"`
	Repo    string `json:"repo"`
	HeadSHA string `json:"headSha"`
	BaseSHA string `json:"baseSha"`
	// ReviewedSHA is what the last review before HeadSHA read, empty when there was none.
	ReviewedSHA string `json:"reviewedSha,omitempty"`
	// PullRequestURL is the open pull request that already has exactly these changes.
	PullRequestURL string `json:"pullRequestUrl,omitempty"`
}

// ReviewsLocally reports whether reviews of session read its local changes
// instead of a pull request.
func (p ProjectRecord) ReviewsLocally(session SessionRecord) bool {
	return session.Kind == KindWorker && string(session.ProjectID) == p.ID && p.Kind.WithDefault() != ProjectKindScratch && p.Config.ReviewsLocally()
}

// AtReviewLimit reports whether one more review asking for changes needs the
// person's decision. Only automatic reviews repeat, so only they are limited.
func (p LocalReviewProgress) AtReviewLimit(session SessionRecord, config ProjectConfig) bool {
	return session.AutoReviewEnabled && !p.Granted && p.Fixes+1 >= config.ReviewLimitOrDefault()
}
