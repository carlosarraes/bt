package pr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/carlosarraes/bt/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const tasksPayload = `{"values":[
	{"id":77357397,"state":"UNRESOLVED","content":{"raw":"Template filled"},"creator":{"display_name":"Ana Lima"},"created_on":"2026-11-30T21:16:58Z","comment":{"id":914861422}},
	{"id":9007199254740993,"state":"RESOLVED","content":{"raw":"Add tests"},"created_on":"2026-11-29T10:00:00Z"}
]}`

func TestTasksList_Table(t *testing.T) {
	useTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/repositories/w/r/pullrequests/5330/tasks", r.URL.Path)
		fmt.Fprint(w, tasksPayload)
	})

	var out bytes.Buffer
	cmd := &TasksListCmd{PRID: "5330", Output: "table", Out: &out}
	require.NoError(t, cmd.Run(context.Background()))

	got := out.String()
	assert.Contains(t, got, "STATE")
	assert.Contains(t, got, "77357397")
	assert.Contains(t, got, "UNRESOLVED")
	assert.Contains(t, got, "Ana Lima")
	assert.Contains(t, got, "#914861422")
	assert.Contains(t, got, "Template filled")
	assert.Contains(t, got, "9007199254740993")
	assert.Contains(t, got, "RESOLVED")
}

func TestTasksList_JSONWithStateFilter(t *testing.T) {
	formatted := useTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, `state="UNRESOLVED"`, r.URL.Query().Get("q"))
		fmt.Fprint(w, `{"values":[{"id":77357397,"state":"UNRESOLVED","content":{"raw":"Template filled"}}]}`)
	})

	cmd := &TasksListCmd{PRID: "5330", State: "unresolved", Output: "json"}
	require.NoError(t, cmd.Run(context.Background()))

	var tasks []api.PullRequestTask
	require.NoError(t, json.Unmarshal(formatted.Bytes(), &tasks))
	require.Len(t, tasks, 1)
	assert.Equal(t, int64(77357397), tasks[0].ID)
}

func TestTasksList_InvalidState(t *testing.T) {
	cmd := &TasksListCmd{PRID: "5330", State: "done"}
	assert.ErrorContains(t, cmd.Run(context.Background()), "invalid --state")
}

func TestTasksResolve_RequiresTaskID(t *testing.T) {
	requests := 0
	useTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
	})

	for _, reopen := range []bool{false, true} {
		cmd := &TasksStateCmd{PRID: "5330", Reopen: reopen}
		assert.ErrorContains(t, cmd.Run(context.Background()), "at least one task ID")
	}
	assert.Zero(t, requests, "no request may be sent without a task ID")
}

func TestTasksResolveAndReopen_PUT(t *testing.T) {
	cases := map[bool]string{false: api.TaskStateResolved, true: api.TaskStateUnresolved}
	for reopen, wantState := range cases {
		t.Run(wantState, func(t *testing.T) {
			var puts []string
			useTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodGet:
					fmt.Fprint(w, `{"id":77357397,"state":"UNRESOLVED","content":{"raw":"Template filled"}}`)
				case http.MethodPut:
					var body struct {
						State string `json:"state"`
					}
					require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					puts = append(puts, r.URL.Path+" "+body.State)
					fmt.Fprintf(w, `{"id":77357397,"state":"%s"}`, body.State)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				}
			})

			var out bytes.Buffer
			cmd := &TasksStateCmd{PRID: "5330", TaskIDs: []string{"#77357397"}, Reopen: reopen, Output: "table", Out: &out}
			require.NoError(t, cmd.Run(context.Background()))
			assert.Equal(t, []string{"/repositories/w/r/pullrequests/5330/tasks/77357397 " + wantState}, puts)
			assert.Contains(t, out.String(), "task 77357397")
		})
	}
}

func TestParseTaskIDs(t *testing.T) {
	ids, err := parseTaskIDs([]string{"1", "#9007199254740993"})
	require.NoError(t, err)
	assert.Equal(t, []int64{1, 9007199254740993}, ids)
	_, err = parseTaskIDs([]string{"x"})
	assert.Error(t, err)
	_, err = parseTaskIDs(nil)
	assert.Error(t, err)
}

func TestTasksList_StripsTerminalEscapes(t *testing.T) {
	useTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"values":[{"id":1,"state":"UNRESOLVED","content":{"raw":"fix \u001b]52;c;ZXZpbA==\u0007this\u009b"},"creator":{"display_name":"Ana\u001b[2J"}}]}`)
	})
	var out bytes.Buffer
	require.NoError(t, (&TasksListCmd{PRID: "1", Output: "table", Out: &out}).Run(context.Background()))
	assert.NotContains(t, out.String(), "\x1b")
	assert.NotContains(t, out.String(), "\a")
	assert.NotContains(t, out.String(), "\u009b")
	assert.Contains(t, out.String(), "Ana[2J")
}
