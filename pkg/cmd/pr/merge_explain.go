package pr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/carlosarraes/bt/pkg/api"
	"github.com/carlosarraes/bt/pkg/output"
)

const (
	MergeReportSourceAPI      = "mergeability_api"
	MergeReportSourceFallback = "fallback"
)

// MergeReport explains why a pull request can or cannot be merged. Checks come
// from the Bitbucket Mergeability API; Fallback is used when that endpoint is
// unavailable and is assembled from tasks, comments, reviewers and statuses.
type MergeReport struct {
	PullRequestID     int                     `json:"pull_request_id"`
	Source            string                  `json:"source"`
	FallbackReason    string                  `json:"fallback_reason,omitempty"`
	Checks            []api.MergeabilityCheck `json:"checks,omitempty"`
	UnresolvedThreads *int                    `json:"unresolved_comment_threads,omitempty"`
	Fallback          *FallbackMergeReport    `json:"fallback,omitempty"`
}

// FallbackMergeReport cannot know which rules the repository enforces, so it
// reports raw counts rather than pass/fail verdicts.
type FallbackMergeReport struct {
	State             string   `json:"state"`
	UnresolvedTasks   int      `json:"unresolved_tasks"`
	UnresolvedThreads int      `json:"unresolved_comment_threads"`
	Approvals         int      `json:"approvals"`
	Reviewers         int      `json:"reviewers"`
	ChangesRequested  int      `json:"changes_requested"`
	FailedBuilds      []string `json:"failed_builds,omitempty"`
	PendingBuilds     []string `json:"pending_builds,omitempty"`
	Errors            []string `json:"errors,omitempty"`
}

// BlockingFailures returns checks that stop the merge: anything blocking that
// has not passed or been skipped.
func (r *MergeReport) BlockingFailures() []api.MergeabilityCheck {
	var out []api.MergeabilityCheck
	for _, c := range r.Checks {
		if c.Blocking && c.Status != api.MergeCheckPassed && c.Status != api.MergeCheckSkipped {
			out = append(out, c)
		}
	}
	return out
}

func buildMergeReport(ctx context.Context, client *api.Client, workspace, repo string, prID int) (*MergeReport, error) {
	report := &MergeReport{PullRequestID: prID}
	prs := client.PullRequests

	checks, err := prs.GetMergeabilityChecks(ctx, workspace, repo, prID)
	if err == nil {
		report.Source = MergeReportSourceAPI
		report.Checks = checks
		if comments, cerr := prs.GetAllComments(ctx, workspace, repo, prID); cerr == nil {
			n := countUnresolvedThreads(comments)
			report.UnresolvedThreads = &n
		}
		return report, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	report.Source = MergeReportSourceFallback
	report.FallbackReason = mergeabilityUnavailableReason(err)
	fb, err := buildFallbackReport(ctx, prs, workspace, repo, prID)
	if err != nil {
		return nil, err
	}
	report.Fallback = fb
	return report, nil
}

func mergeabilityUnavailableReason(err error) string {
	var bbErr *api.BitbucketError
	if errors.As(err, &bbErr) && bbErr.StatusCode == 404 {
		return "mergeability checks endpoint returned 404"
	}
	return "mergeability checks endpoint failed: " + err.Error()
}

func buildFallbackReport(ctx context.Context, prs *api.PullRequestService, workspace, repo string, prID int) (*FallbackMergeReport, error) {
	pr, err := prs.GetPullRequest(ctx, workspace, repo, prID)
	if err != nil {
		return nil, handlePullRequestAPIError(err)
	}

	fb := &FallbackMergeReport{State: pr.State}
	for _, p := range pr.Participants {
		if p == nil {
			continue
		}
		if p.Approved {
			fb.Approvals++
		}
		if p.State == "changes_requested" {
			fb.ChangesRequested++
		}
	}
	fb.Reviewers = len(pr.Reviewers)

	if tasks, err := prs.ListTasks(ctx, workspace, repo, prID, api.TaskStateUnresolved); err != nil {
		fb.Errors = append(fb.Errors, "tasks: "+err.Error())
	} else {
		fb.UnresolvedTasks = len(tasks)
	}

	if comments, err := prs.GetAllComments(ctx, workspace, repo, prID); err != nil {
		fb.Errors = append(fb.Errors, "comments: "+err.Error())
	} else {
		fb.UnresolvedThreads = countUnresolvedThreads(comments)
	}

	if statuses, err := prs.GetPullRequestStatuses(ctx, workspace, repo, prID); err != nil {
		fb.Errors = append(fb.Errors, "build statuses: "+err.Error())
	} else {
		for _, s := range statuses {
			name := s.Name
			if name == "" {
				name = s.Key
			}
			switch s.State {
			case "FAILED", "STOPPED":
				fb.FailedBuilds = append(fb.FailedBuilds, name)
			case "INPROGRESS":
				fb.PendingBuilds = append(fb.PendingBuilds, name)
			}
		}
	}
	return fb, nil
}

// countUnresolvedThreads counts unresolved inline (code) threads, the ones
// Bitbucket's pull request page reports. General comments, such as bot
// summaries, also appear in `bt pr comments --unresolved` but are not counted.
func countUnresolvedThreads(comments []api.PullRequestComment) int {
	n := 0
	for _, c := range filterDeletedComments(comments) {
		if c.Parent == nil && c.Resolution == nil && c.Inline != nil {
			n++
		}
	}
	return n
}

func plural(n int, singular, pluralForm string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %s", n, pluralForm)
}

// formatValue renders requirement/observed values. Bitbucket sends either a
// bare number or an object such as {"unresolved_task_count": 1}.
func formatValue(v any) string {
	switch t := v.(type) {
	case nil:
		return "?"
	case float64:
		if t == float64(int64(t)) {
			return fmt.Sprintf("%d", int64(t))
		}
		return fmt.Sprintf("%g", t)
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, humanize(k)+" "+formatValue(t[k]))
		}
		return strings.Join(parts, ", ")
	default:
		return fmt.Sprintf("%v", t)
	}
}

// numberIn extracts a count from a bare number or from the single numeric
// field of an object-shaped value.
func numberIn(v any) (int, bool) {
	switch t := v.(type) {
	case float64:
		return int(t), true
	case map[string]any:
		found, n := 0, 0
		for _, val := range t {
			if f, ok := val.(float64); ok {
				found++
				n = int(f)
			}
		}
		return n, found == 1
	}
	return 0, false
}

func countOrUnknown(v any) string {
	if n, ok := numberIn(v); ok {
		return fmt.Sprintf("%d", n)
	}
	return "?"
}

// describeCheck turns a mergeability check into plain language plus an
// optional follow-up command.
func describeCheck(c api.MergeabilityCheck, prID int) (string, string) {
	switch c.Type {
	case "pullrequest_state_check":
		if c.State != "" && c.State != "OPEN" {
			return withDetail("pull request is "+strings.ToLower(c.State), c), ""
		}
		return withDetail("pull request is not open", c), ""
	case "current_user_permission_check":
		return withDetail("you do not have permission to merge", c), ""
	case "git_mergeability_check":
		switch c.Reason {
		case "conflicts":
			return "merge conflicts", fmt.Sprintf("bt pr update-branch %d", prID)
		case "merge_impossible":
			return withDetail("git cannot merge this branch", c), ""
		case "clean", "":
			return withDetail("git mergeability", c), ""
		default:
			return "git mergeability: " + c.Reason, ""
		}
	case "standard_merge_check":
		return describeStandardCheck(c, prID)
	case "custom_pre_merge_check", "custom_on_merge_check":
		label := "custom merge check"
		if name := checkName(c); name != "" {
			label += " " + name
		}
		return withDetail(label, c), ""
	case "merge_queue_check":
		return withDetail("merge queue", c), ""
	default:
		return withDetail(humanize(c.Type), c), ""
	}
}

func checkName(c api.MergeabilityCheck) string {
	if c.Name != "" {
		return c.Name
	}
	if c.Check != nil {
		return c.Check.Name
	}
	return ""
}

// describeStandardCheck matches on keywords because Bitbucket reports short
// kinds ("resolved_tasks") while branch restrictions use long ones
// ("require_tasks_to_be_completed"); both refer to the same rule.
func describeStandardCheck(c api.MergeabilityCheck, prID int) (string, string) {
	kind := c.CheckKind()
	switch {
	case strings.Contains(kind, "task"):
		if n, ok := numberIn(c.Observed); ok {
			return plural(n, "unresolved task", "unresolved tasks"), fmt.Sprintf("bt pr tasks list %d --state unresolved", prID)
		}
		return "unresolved tasks", fmt.Sprintf("bt pr tasks list %d --state unresolved", prID)
	case strings.Contains(kind, "comment"):
		hint := fmt.Sprintf("bt pr comments %d --unresolved", prID)
		if n, ok := numberIn(c.Observed); ok {
			return plural(n, "unresolved comment thread", "unresolved comment threads"), hint
		}
		return "unresolved comment threads", hint
	case strings.Contains(kind, "default_reviewer"):
		return fmt.Sprintf("%s of %s required default-reviewer approvals", countOrUnknown(c.Observed), countOrUnknown(c.Requirement)), ""
	case strings.Contains(kind, "approval"):
		return fmt.Sprintf("%s of %s required approvals", countOrUnknown(c.Observed), countOrUnknown(c.Requirement)), ""
	case strings.Contains(kind, "changes_requested"):
		return "changes requested by a reviewer", ""
	case strings.Contains(kind, "build"):
		return "failing or in-progress builds", fmt.Sprintf("bt pr checks %d", prID)
	case strings.Contains(kind, "behind"):
		return fmt.Sprintf("branch is %s commits behind (max %s)", countOrUnknown(c.Observed), countOrUnknown(c.Requirement)),
			fmt.Sprintf("bt pr update-branch %d", prID)
	default:
		label := humanize(kind)
		if label == "" {
			label = "merge check"
		}
		if c.Requirement != nil || c.Observed != nil {
			label += fmt.Sprintf(" (observed: %s; required: %s)", formatValue(c.Observed), formatValue(c.Requirement))
		}
		return withDetail(label, c), ""
	}
}

func withDetail(label string, c api.MergeabilityCheck) string {
	if c.Message != "" {
		return label + ": " + c.Message
	}
	return label
}

func humanize(s string) string {
	return strings.ReplaceAll(s, "_", " ")
}

// mentionsCommentThreads reports whether any check already covers unresolved
// comment threads, so the separately counted total is not printed twice.
func mentionsCommentThreads(checks []api.MergeabilityCheck) bool {
	for _, c := range checks {
		if strings.Contains(c.CheckKind(), "comment") || strings.Contains(c.Type, "comment") {
			return true
		}
	}
	return false
}

func renderMergeReport(w io.Writer, r *MergeReport) {
	if r.Source == MergeReportSourceFallback {
		renderFallbackReport(w, r)
		return
	}

	fmt.Fprintf(w, "Merge checks for pull request #%d (Bitbucket mergeability API):\n", r.PullRequestID)
	passed, skipped := 0, 0
	for _, c := range r.Checks {
		var marker string
		switch {
		case c.Status == api.MergeCheckPassed:
			passed++
			continue
		case c.Status == api.MergeCheckSkipped:
			skipped++
			continue
		case c.Status == api.MergeCheckFailed && c.Blocking:
			marker = "✗ blocking   "
		case c.Status == api.MergeCheckFailed:
			marker = "! not blocking"
		case c.Status == api.MergeCheckPending:
			marker = "… pending    "
		default:
			marker = "? " + strings.ToLower(c.Status)
		}
		text, hint := describeCheck(c, r.PullRequestID)
		text = output.StripControl(text)
		if c.Status == api.MergeCheckPending && c.Blocking {
			text += " (blocking)"
		}
		fmt.Fprintf(w, "  %s %s\n", marker, text)
		if hint != "" {
			fmt.Fprintf(w, "                 → %s\n", hint)
		}
	}
	if passed > 0 || skipped > 0 {
		fmt.Fprintf(w, "  ✓ %s passed", plural(passed, "check", "checks"))
		if skipped > 0 {
			fmt.Fprintf(w, ", %d skipped", skipped)
		}
		fmt.Fprintln(w)
	}
	if r.UnresolvedThreads != nil && *r.UnresolvedThreads > 0 && !mentionsCommentThreads(r.Checks) {
		fmt.Fprintf(w, "  ℹ %s (not reported as a merge check)\n", plural(*r.UnresolvedThreads, "unresolved comment thread", "unresolved comment threads"))
		fmt.Fprintf(w, "                 → bt pr comments %d --unresolved\n", r.PullRequestID)
	}

	if blocking := len(r.BlockingFailures()); blocking > 0 {
		verb := "prevent"
		if blocking == 1 {
			verb = "prevents"
		}
		fmt.Fprintf(w, "Result: %s %s merging.\n", plural(blocking, "blocking check", "blocking checks"), verb)
	} else {
		fmt.Fprintln(w, "Result: no blocking checks; the merge endpoint should accept this pull request.")
	}
}

func renderFallbackReport(w io.Writer, r *MergeReport) {
	fb := r.Fallback
	id := r.PullRequestID
	fmt.Fprintf(w, "Merge readiness for pull request #%d (fallback, not the mergeability API: %s).\n", id, output.StripControl(r.FallbackReason))
	fmt.Fprintln(w, "Assembled from tasks, comments, reviewers and build statuses; it cannot tell which rules are enforced.")

	if fb.State != "" && fb.State != "OPEN" {
		fmt.Fprintf(w, "  ✗ pull request is %s\n", strings.ToLower(fb.State))
	}
	if fb.UnresolvedTasks > 0 {
		fmt.Fprintf(w, "  ✗ %s\n                 → bt pr tasks list %d --state unresolved\n", plural(fb.UnresolvedTasks, "unresolved task", "unresolved tasks"), id)
	} else {
		fmt.Fprintln(w, "  ✓ no unresolved tasks")
	}
	if fb.UnresolvedThreads > 0 {
		fmt.Fprintf(w, "  ✗ %s\n                 → bt pr comments %d --unresolved\n", plural(fb.UnresolvedThreads, "unresolved comment thread", "unresolved comment threads"), id)
	} else {
		fmt.Fprintln(w, "  ✓ no unresolved comment threads")
	}
	approvalMarker := "✓"
	if fb.Approvals == 0 {
		approvalMarker = "✗"
	}
	fmt.Fprintf(w, "  %s %s from %s (required count unknown without the mergeability API)\n",
		approvalMarker, plural(fb.Approvals, "approval", "approvals"), plural(fb.Reviewers, "reviewer", "reviewers"))
	if fb.ChangesRequested > 0 {
		fmt.Fprintf(w, "  ✗ changes requested by %s\n", plural(fb.ChangesRequested, "reviewer", "reviewers"))
	}
	if len(fb.FailedBuilds) > 0 {
		fmt.Fprintf(w, "  ✗ failing builds: %s\n                 → bt pr checks %d\n", output.StripControl(strings.Join(fb.FailedBuilds, ", ")), id)
	}
	if len(fb.PendingBuilds) > 0 {
		fmt.Fprintf(w, "  … in-progress builds: %s\n", output.StripControl(strings.Join(fb.PendingBuilds, ", ")))
	}
	fmt.Fprintln(w, "  ? merge conflicts: not checked by the fallback")
	for _, e := range fb.Errors {
		fmt.Fprintf(w, "  ! could not fetch %s\n", output.StripControl(e))
	}
}
