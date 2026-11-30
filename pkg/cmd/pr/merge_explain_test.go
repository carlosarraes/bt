package pr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/carlosarraes/bt/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pr5330Checks mirrors a PR with one open task and no approvals where two
// approvals are required. Unresolved threads are not reported as a check.
const pr5330Checks = `{"size":6,"values":[
	{"type":"pullrequest_state_check","status":"PASSED","required":true,"blocking":false,"state":"OPEN"},
	{"type":"current_user_permission_check","status":"PASSED","required":true,"blocking":false},
	{"type":"git_mergeability_check","status":"PASSED","required":true,"blocking":false,"reason":"clean"},
	{"type":"standard_merge_check","status":"FAILED","required":true,"blocking":true,"check":{"type":"standard_merge_check_definition","kind":"resolved_tasks"},"requirement":{"unresolved_tasks_allowed":false},"observed":{"unresolved_task_count":1}},
	{"type":"standard_merge_check","status":"FAILED","required":true,"blocking":true,"check":{"kind":"approvals"},"requirement":{"minimum_approvals":2},"observed":{"approval_count":0}},
	{"type":"standard_merge_check","status":"FAILED","required":false,"blocking":false,"check":{"kind":"successful_builds"},"requirement":{"minimum_successful_builds":1},"observed":{"successful_build_count":0}}
]}`

func pr5330Comments() string {
	var values []string
	for i := 1; i <= 6; i++ {
		values = append(values, fmt.Sprintf(`{"id":%d,"inline":{"path":"a.go","to":%d},"user":{"display_name":"Reviewer"}}`, 100+i, i))
	}
	values = append(values,
		`{"id":200,"user":{"display_name":"Snyk"},"content":{"raw":"checks passed"}}`,
		`{"id":201,"inline":{"path":"b.go"},"resolution":{"type":"comment_resolution"}}`,
		`{"id":202,"parent":{"id":101},"inline":{"path":"a.go"}}`,
	)
	return `{"values":[` + strings.Join(values, ",") + `]}`
}

const openPR = `{"id":5330,"state":"OPEN","title":"Paywall","participants":[{"user":{"display_name":"R1"},"role":"REVIEWER","approved":false}],"reviewers":[{"display_name":"R1"},{"display_name":"R2"}]}`

// readOnlyHandler serves the mergeability/fallback endpoints and fails the test
// on anything but GET, so --explain can never merge.
func readOnlyHandler(t *testing.T, checksStatus int, checksBody string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repositories/w/r/pullrequests/5330/mergeability/checks":
			w.WriteHeader(checksStatus)
			fmt.Fprint(w, checksBody)
		case "/repositories/w/r/pullrequests/5330/comments":
			fmt.Fprint(w, pr5330Comments())
		case "/repositories/w/r/pullrequests/5330":
			fmt.Fprint(w, openPR)
		case "/repositories/w/r/pullrequests/5330/tasks":
			fmt.Fprint(w, `{"values":[{"id":77357397,"state":"UNRESOLVED","content":{"raw":"Template filled"}}]}`)
		case "/repositories/w/r/pullrequests/5330/statuses":
			fmt.Fprint(w, `{"values":[{"key":"pipeline","name":"Pipeline #12","state":"FAILED"},{"key":"sonar","state":"INPROGRESS"},{"key":"ok","state":"SUCCESSFUL"}]}`)
		default:
			t.Errorf("unexpected GET %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func TestMergeExplain_PR5330Shape(t *testing.T) {
	useTestServer(t, readOnlyHandler(t, http.StatusOK, pr5330Checks))

	var out bytes.Buffer
	cmd := &MergeCmd{PRID: "5330", Explain: true, Output: "table", Out: &out}
	require.NoError(t, cmd.Run(context.Background()))

	got := out.String()
	assert.Contains(t, got, "mergeability API")
	assert.Contains(t, got, "✗ blocking    1 unresolved task")
	assert.Contains(t, got, "bt pr tasks list 5330 --state unresolved")
	assert.Contains(t, got, "✗ blocking    0 of 2 required approvals")
	assert.Contains(t, got, "! not blocking failing or in-progress builds")
	assert.Contains(t, got, "6 unresolved comment threads (not reported as a merge check)")
	assert.Contains(t, got, "bt pr comments 5330 --unresolved")
	assert.Contains(t, got, "✓ 3 checks passed")
	assert.Contains(t, got, "Result: 2 blocking checks prevent merging.")
}

func TestMergeExplain_JSONIsStructuredChecks(t *testing.T) {
	formatted := useTestServer(t, readOnlyHandler(t, http.StatusOK, pr5330Checks))

	cmd := &MergeCmd{PRID: "5330", Explain: true, Output: "json"}
	require.NoError(t, cmd.Run(context.Background()))

	var report MergeReport
	require.NoError(t, json.Unmarshal(formatted.Bytes(), &report))
	assert.Equal(t, MergeReportSourceAPI, report.Source)
	require.Len(t, report.Checks, 6)
	require.Len(t, report.BlockingFailures(), 2)
	require.NotNil(t, report.UnresolvedThreads)
	assert.Equal(t, 6, *report.UnresolvedThreads)
}

func TestMergeExplain_FallbackOn404(t *testing.T) {
	useTestServer(t, readOnlyHandler(t, http.StatusNotFound, `{"type":"error","error":{"message":"Resource not found"}}`))

	var out bytes.Buffer
	cmd := &MergeCmd{PRID: "5330", Explain: true, Output: "table", Out: &out}
	require.NoError(t, cmd.Run(context.Background()))

	got := out.String()
	assert.Contains(t, got, "fallback, not the mergeability API")
	assert.Contains(t, got, "returned 404")
	assert.Contains(t, got, "✗ 1 unresolved task")
	assert.Contains(t, got, "✗ 6 unresolved comment threads")
	assert.Contains(t, got, "✗ 0 approvals from 2 reviewers")
	assert.Contains(t, got, "failing builds: Pipeline #12")
	assert.Contains(t, got, "in-progress builds: sonar")
}

func TestMergeExplain_FallbackJSON(t *testing.T) {
	formatted := useTestServer(t, readOnlyHandler(t, http.StatusNotFound, `{"type":"error","error":{"message":"Resource not found"}}`))

	cmd := &MergeCmd{PRID: "5330", Explain: true, Output: "json"}
	require.NoError(t, cmd.Run(context.Background()))

	var report MergeReport
	require.NoError(t, json.Unmarshal(formatted.Bytes(), &report))
	assert.Equal(t, MergeReportSourceFallback, report.Source)
	require.NotNil(t, report.Fallback)
	assert.Equal(t, 1, report.Fallback.UnresolvedTasks)
	assert.Equal(t, 6, report.Fallback.UnresolvedThreads)
	assert.Equal(t, 0, report.Fallback.Approvals)
	assert.Equal(t, []string{"Pipeline #12"}, report.Fallback.FailedBuilds)
}

func TestMerge_FailureIncludesExplanation(t *testing.T) {
	merges := 0
	explain := readOnlyHandler(t, http.StatusOK, pr5330Checks)
	useTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/repositories/w/r/pullrequests/5330/merge" {
			merges++
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"type":"error","error":{"message":"1 failed merge check"}}`)
			return
		}
		explain(w, r)
	})

	cmd := &MergeCmd{PRID: "5330", Force: true, Output: "table"}
	err := cmd.Run(context.Background())
	require.Error(t, err)
	assert.Equal(t, 1, merges, "the merge must not be retried")
	msg := err.Error()
	assert.True(t, strings.HasPrefix(msg, "merge failed: 1 failed merge check"), msg)
	assert.Contains(t, msg, "1 unresolved task")
	assert.Contains(t, msg, "0 of 2 required approvals")
}

func TestDescribeCheck(t *testing.T) {
	cases := []struct {
		check api.MergeabilityCheck
		want  string
	}{
		{api.MergeabilityCheck{Type: "git_mergeability_check", Reason: "conflicts"}, "merge conflicts"},
		{api.MergeabilityCheck{Type: "standard_merge_check", Kind: "require_tasks_to_be_completed", Observed: float64(3)}, "3 unresolved tasks"},
		{api.MergeabilityCheck{Type: "standard_merge_check", Kind: "require_default_reviewer_approvals_to_merge", Observed: float64(1), Requirement: float64(2)}, "1 of 2 required default-reviewer approvals"},
		{api.MergeabilityCheck{Type: "standard_merge_check", Kind: "require_no_changes_requested"}, "changes requested by a reviewer"},
		{api.MergeabilityCheck{Type: "standard_merge_check", Kind: "maximum_commits_behind", Observed: float64(12), Requirement: float64(5)}, "branch is 12 commits behind (max 5)"},
		{api.MergeabilityCheck{Type: "custom_pre_merge_check", Name: "jira", Message: "issue not done"}, "custom merge check jira: issue not done"},
		{api.MergeabilityCheck{Type: "pullrequest_state_check", State: "MERGED"}, "pull request is merged"},
	}
	for _, c := range cases {
		got, _ := describeCheck(c.check, 1)
		assert.Equal(t, c.want, got)
	}
}
