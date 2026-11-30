package api

import (
	"context"
	"fmt"
	"net/url"
	"time"
)

// Task states accepted by the Bitbucket pull request tasks API.
const (
	TaskStateResolved   = "RESOLVED"
	TaskStateUnresolved = "UNRESOLVED"
)

// PullRequestTask is a task attached to a pull request. Bitbucket task IDs are
// 64-bit, unlike comment IDs.
type PullRequestTask struct {
	ID         int64                      `json:"id"`
	State      string                     `json:"state"`
	Content    *PullRequestCommentContent `json:"content,omitempty"`
	Creator    *User                      `json:"creator,omitempty"`
	Pending    bool                       `json:"pending,omitempty"`
	CreatedOn  *time.Time                 `json:"created_on,omitempty"`
	UpdatedOn  *time.Time                 `json:"updated_on,omitempty"`
	ResolvedOn *time.Time                 `json:"resolved_on,omitempty"`
	ResolvedBy *User                      `json:"resolved_by,omitempty"`
	Comment    *PullRequestComment        `json:"comment,omitempty"`
}

type taskContentUpdate struct {
	Raw string `json:"raw"`
}

type taskUpdateRequest struct {
	State   string             `json:"state"`
	Content *taskContentUpdate `json:"content,omitempty"`
}

func tasksEndpoint(workspace, repoSlug string, prID int) (string, error) {
	if workspace == "" || repoSlug == "" {
		return "", NewValidationError("workspace and repository slug are required", "")
	}
	if prID <= 0 {
		return "", NewValidationError("pull request ID must be positive", "")
	}
	return fmt.Sprintf("repositories/%s/%s/pullrequests/%d/tasks", workspace, repoSlug, prID), nil
}

// ListTasks returns every task on a pull request. state is optional
// (RESOLVED/UNRESOLVED) and is applied server-side through the q filter.
func (p *PullRequestService) ListTasks(ctx context.Context, workspace, repoSlug string, prID int, state string) ([]PullRequestTask, error) {
	endpoint, err := tasksEndpoint(workspace, repoSlug, prID)
	if err != nil {
		return nil, err
	}
	if state != "" {
		endpoint += "?q=" + url.QueryEscape(fmt.Sprintf(`state="%s"`, state))
	}

	var tasks []PullRequestTask
	paginator := p.client.Paginate(endpoint, &PageOptions{Page: 1, PageLen: 100})
	if err := paginator.FetchAllTyped(ctx, &tasks); err != nil {
		return nil, err
	}
	return tasks, nil
}

// GetTask fetches a single task.
func (p *PullRequestService) GetTask(ctx context.Context, workspace, repoSlug string, prID int, taskID int64) (*PullRequestTask, error) {
	endpoint, err := tasksEndpoint(workspace, repoSlug, prID)
	if err != nil {
		return nil, err
	}
	if taskID <= 0 {
		return nil, NewValidationError("task ID must be positive", "")
	}
	var task PullRequestTask
	if err := p.client.GetJSON(ctx, fmt.Sprintf("%s/%d", endpoint, taskID), &task); err != nil {
		return nil, err
	}
	return &task, nil
}

// SetTaskState resolves or reopens a task. Bitbucket validates content on PUT,
// so the task's current text is sent back unchanged alongside the new state.
func (p *PullRequestService) SetTaskState(ctx context.Context, workspace, repoSlug string, prID int, taskID int64, state string) (*PullRequestTask, error) {
	if state != TaskStateResolved && state != TaskStateUnresolved {
		return nil, NewValidationError("task state must be RESOLVED or UNRESOLVED", state)
	}
	current, err := p.GetTask(ctx, workspace, repoSlug, prID, taskID)
	if err != nil {
		return nil, err
	}

	endpoint, _ := tasksEndpoint(workspace, repoSlug, prID)
	body := taskUpdateRequest{State: state}
	if current.Content != nil {
		body.Content = &taskContentUpdate{Raw: current.Content.Raw}
	}
	var updated PullRequestTask
	if err := p.client.PutJSON(ctx, fmt.Sprintf("%s/%d", endpoint, taskID), body, &updated); err != nil {
		return nil, err
	}
	return &updated, nil
}
