package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bigTaskID is above 2^53, so it only survives decoding as an int64.
const bigTaskID int64 = 9007199254740993

func TestListTasks_PaginatesAndFilters(t *testing.T) {
	var serverURL string
	var queries []string
	client := newTestPRClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/repositories/w/r/pullrequests/7/tasks", r.URL.Path)
		queries = append(queries, r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("page") == "2" {
			fmt.Fprintf(w, `{"values":[{"id":%d,"state":"UNRESOLVED","content":{"raw":"second page"}}]}`, bigTaskID)
			return
		}
		fmt.Fprintf(w, `{"values":[{"id":11,"state":"UNRESOLVED","content":{"raw":"Template filled"},"creator":{"display_name":"Ana"},"comment":{"id":42}}],"next":"%s/repositories/w/r/pullrequests/7/tasks?page=2&pagelen=100"}`, serverURL)
	})
	serverURL = client.BaseURL()

	tasks, err := client.PullRequests.ListTasks(context.Background(), "w", "r", 7, TaskStateUnresolved)
	require.NoError(t, err)
	require.Len(t, tasks, 2)
	assert.Equal(t, int64(11), tasks[0].ID)
	assert.Equal(t, "Ana", tasks[0].Creator.DisplayName)
	assert.Equal(t, 42, tasks[0].Comment.ID)
	assert.Equal(t, bigTaskID, tasks[1].ID)

	require.NotEmpty(t, queries)
	assert.Contains(t, queries[0], "pagelen=100")
	assert.Contains(t, queries[0], `q=state%3D%22UNRESOLVED%22`)
}

func TestListTasks_NoStateHasNoFilter(t *testing.T) {
	client := newTestPRClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.URL.Query().Get("q"))
		fmt.Fprint(w, `{"values":[]}`)
	})
	tasks, err := client.PullRequests.ListTasks(context.Background(), "w", "r", 7, "")
	require.NoError(t, err)
	assert.Empty(t, tasks)
}

func TestSetTaskState_SendsStateAndExistingContent(t *testing.T) {
	for _, state := range []string{TaskStateResolved, TaskStateUnresolved} {
		t.Run(state, func(t *testing.T) {
			var putBody map[string]any
			var putPath string
			client := newTestPRClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.Method {
				case http.MethodGet:
					fmt.Fprintf(w, `{"id":%d,"state":"UNRESOLVED","content":{"raw":"Template filled"}}`, bigTaskID)
				case http.MethodPut:
					putPath = r.URL.Path
					b, _ := io.ReadAll(r.Body)
					require.NoError(t, json.Unmarshal(b, &putBody))
					fmt.Fprintf(w, `{"id":%d,"state":"%s","content":{"raw":"Template filled"}}`, bigTaskID, state)
				default:
					t.Errorf("unexpected %s", r.Method)
				}
			})

			task, err := client.PullRequests.SetTaskState(context.Background(), "w", "r", 7, bigTaskID, state)
			require.NoError(t, err)
			assert.Equal(t, fmt.Sprintf("/repositories/w/r/pullrequests/7/tasks/%d", bigTaskID), putPath)
			assert.Equal(t, state, putBody["state"])
			assert.Equal(t, map[string]any{"raw": "Template filled"}, putBody["content"])
			assert.Equal(t, state, task.State)
			assert.Equal(t, bigTaskID, task.ID)
		})
	}
}

func TestSetTaskState_RejectsUnknownState(t *testing.T) {
	client := newTestPRClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("no request expected, got %s %s", r.Method, r.URL.Path)
	})
	_, err := client.PullRequests.SetTaskState(context.Background(), "w", "r", 7, 1, "DONE")
	require.Error(t, err)
}

func TestGetMergeabilityChecks_ParsesBlockingAndNonBlocking(t *testing.T) {
	client := newTestPRClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/repositories/w/r/pullrequests/7/mergeability/checks", r.URL.Path)
		fmt.Fprint(w, `{"size":3,"values":[
			{"type":"git_mergeability_check","status":"PASSED","required":true,"blocking":false,"reason":"clean"},
			{"type":"standard_merge_check","status":"FAILED","required":true,"blocking":true,"check":{"type":"standard_merge_check_definition","kind":"resolved_tasks"},"requirement":{"unresolved_tasks_allowed":false},"observed":{"unresolved_task_count":1}},
			{"type":"standard_merge_check","status":"FAILED","required":false,"blocking":false,"kind":"require_approvals_to_merge","requirement":2,"observed":0}
		]}`)
	})

	checks, err := client.PullRequests.GetMergeabilityChecks(context.Background(), "w", "r", 7)
	require.NoError(t, err)
	require.Len(t, checks, 3)

	assert.Equal(t, "clean", checks[0].Reason)
	assert.Equal(t, MergeCheckFailed, checks[1].Status)
	assert.True(t, checks[1].Blocking)
	assert.Equal(t, "resolved_tasks", checks[1].CheckKind())
	assert.Equal(t, MergeCheckFailed, checks[2].Status)
	assert.False(t, checks[2].Blocking)
	assert.Equal(t, "require_approvals_to_merge", checks[2].CheckKind())
}

func TestGetMergeabilityChecks_404(t *testing.T) {
	client := newTestPRClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"type":"error","error":{"message":"Resource not found"}}`)
	})
	_, err := client.PullRequests.GetMergeabilityChecks(context.Background(), "w", "r", 7)
	var bbErr *BitbucketError
	require.True(t, errors.As(err, &bbErr))
	assert.Equal(t, 404, bbErr.StatusCode)
}

func TestParseError_KeepsErrorData(t *testing.T) {
	client := newTestPRClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"type":"error","error":{"message":"1 failed merge check","data":{"merge_checks":["resolved_tasks"]}}}`)
	})
	_, err := client.PullRequests.MergePullRequest(context.Background(), "w", "r", 7, nil)
	var bbErr *BitbucketError
	require.True(t, errors.As(err, &bbErr))
	assert.Equal(t, "1 failed merge check", bbErr.Message)
	assert.Equal(t, []any{"resolved_tasks"}, bbErr.Data["merge_checks"])
}
