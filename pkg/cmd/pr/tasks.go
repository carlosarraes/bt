package pr

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/carlosarraes/bt/pkg/api"
	"github.com/carlosarraes/bt/pkg/output"
)

// TasksListCmd lists the tasks on a pull request.
type TasksListCmd struct {
	PRID       string
	State      string
	Output     string
	NoColor    bool
	Workspace  string
	Repository string
	Out        io.Writer
}

// TasksStateCmd resolves tasks, or reopens them when Reopen is set.
type TasksStateCmd struct {
	PRID       string
	TaskIDs    []string
	Reopen     bool
	Output     string
	NoColor    bool
	Workspace  string
	Repository string
	Out        io.Writer
}

func writerOrStdout(w io.Writer) io.Writer {
	if w == nil {
		return os.Stdout
	}
	return w
}

func openPRContext(ctx context.Context, outputFormat string, noColor bool, workspace, repository string) (*PRContext, error) {
	prCtx, err := newCommandContext(ctx, outputFormat, noColor)
	if err != nil {
		return nil, err
	}
	if workspace != "" {
		prCtx.Workspace = workspace
	}
	if repository != "" {
		prCtx.Repository = repository
	}
	if err := prCtx.ValidateWorkspaceAndRepo(); err != nil {
		return nil, err
	}
	return prCtx, nil
}

func parseTaskState(state string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "", "all":
		return "", nil
	case "unresolved", "open":
		return api.TaskStateUnresolved, nil
	case "resolved":
		return api.TaskStateResolved, nil
	default:
		return "", fmt.Errorf("invalid --state %q: use unresolved or resolved", state)
	}
}

func parseTaskIDs(raw []string) ([]int64, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("specify at least one task ID (see 'bt pr tasks list <pr>')")
	}
	out := make([]int64, 0, len(raw))
	for _, r := range raw {
		id, err := strconv.ParseInt(strings.TrimPrefix(r, "#"), 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("invalid task ID %q: must be a positive integer", r)
		}
		out = append(out, id)
	}
	return out, nil
}

func (cmd *TasksListCmd) Run(ctx context.Context) error {
	state, err := parseTaskState(cmd.State)
	if err != nil {
		return err
	}
	prID, err := ParsePRID(cmd.PRID)
	if err != nil {
		return err
	}
	prCtx, err := openPRContext(ctx, cmd.Output, cmd.NoColor, cmd.Workspace, cmd.Repository)
	if err != nil {
		return err
	}

	tasks, err := prCtx.Client.PullRequests.ListTasks(ctx, prCtx.Workspace, prCtx.Repository, prID, state)
	if err != nil {
		return handlePullRequestAPIError(err)
	}

	switch cmd.Output {
	case "json", "yaml":
		return prCtx.Formatter.Format(tasks)
	default:
		renderTasks(writerOrStdout(cmd.Out), prID, tasks, state)
		return nil
	}
}

func renderTasks(w io.Writer, prID int, tasks []api.PullRequestTask, state string) {
	if len(tasks) == 0 {
		if state != "" {
			fmt.Fprintf(w, "No %s tasks on pull request #%d\n", strings.ToLower(state), prID)
		} else {
			fmt.Fprintf(w, "No tasks on pull request #%d\n", prID)
		}
		return
	}

	fmt.Fprintf(w, "%-12s %-11s %-20s %-16s %-10s %s\n", "ID", "STATE", "AUTHOR", "CREATED", "COMMENT", "TASK")
	for _, t := range tasks {
		author := "Unknown"
		if t.Creator != nil {
			author = output.StripControl(getUserDisplayName(t.Creator))
		}
		created := ""
		if t.CreatedOn != nil {
			created = output.FormatRelativeTime(t.CreatedOn)
		}
		comment := "-"
		if t.Comment != nil && t.Comment.ID > 0 {
			comment = fmt.Sprintf("#%d", t.Comment.ID)
		}
		text := ""
		if t.Content != nil {
			text = strings.Join(strings.Fields(output.StripControl(t.Content.Raw)), " ")
		}
		fmt.Fprintf(w, "%-12d %-11s %-20s %-16s %-10s %s\n", t.ID, t.State, truncate(author, 20), created, comment, text)
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func (cmd *TasksStateCmd) Run(ctx context.Context) error {
	taskIDs, err := parseTaskIDs(cmd.TaskIDs)
	if err != nil {
		return err
	}
	prID, err := ParsePRID(cmd.PRID)
	if err != nil {
		return err
	}
	prCtx, err := openPRContext(ctx, cmd.Output, cmd.NoColor, cmd.Workspace, cmd.Repository)
	if err != nil {
		return err
	}

	state, verb := api.TaskStateResolved, "Resolved"
	if cmd.Reopen {
		state, verb = api.TaskStateUnresolved, "Reopened"
	}

	w := writerOrStdout(cmd.Out)
	structured := cmd.Output == "json" || cmd.Output == "yaml"
	var updated []api.PullRequestTask
	failed := 0
	for _, id := range taskIDs {
		task, err := prCtx.Client.PullRequests.SetTaskState(ctx, prCtx.Workspace, prCtx.Repository, prID, id, state)
		if err != nil {
			failed++
			fmt.Fprintf(os.Stderr, "✗ task %d: %s\n", id, output.StripControl(err.Error()))
			continue
		}
		updated = append(updated, *task)
		if !structured {
			fmt.Fprintf(w, "✓ %s task %d\n", verb, id)
		}
	}

	if structured {
		if err := prCtx.Formatter.Format(updated); err != nil {
			return err
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d task(s) failed", failed, len(taskIDs))
	}
	return nil
}
