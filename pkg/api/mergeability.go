package api

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Mergeability check statuses reported by the Bitbucket Mergeability API.
const (
	MergeCheckPassed  = "PASSED"
	MergeCheckFailed  = "FAILED"
	MergeCheckPending = "PENDING"
	MergeCheckSkipped = "SKIPPED"
	MergeCheckUnknown = "UNKNOWN"
)

// MergeabilityCheck is one check the merge endpoint would run. A FAILED check
// only stops the merge when Blocking is true.
type MergeabilityCheck struct {
	Type        string                `json:"type"`
	Status      string                `json:"status"`
	Required    bool                  `json:"required"`
	Blocking    bool                  `json:"blocking"`
	Kind        string                `json:"kind,omitempty"`
	Check       *MergeCheckDefinition `json:"check,omitempty"`
	Name        string                `json:"name,omitempty"`
	State       string                `json:"state,omitempty"`
	Reason      string                `json:"reason,omitempty"`
	Message     string                `json:"message,omitempty"`
	Requirement any                   `json:"requirement,omitempty"`
	Observed    any                   `json:"observed,omitempty"`
}

// MergeCheckDefinition identifies which rule a standard merge check enforces,
// e.g. {"type":"standard_merge_check_definition","kind":"resolved_tasks"}.
type MergeCheckDefinition struct {
	Type string `json:"type,omitempty"`
	Kind string `json:"kind,omitempty"`
	Name string `json:"name,omitempty"`
}

// CheckKind returns the rule kind, which Bitbucket reports under check.kind;
// a top-level kind is accepted too.
func (c MergeabilityCheck) CheckKind() string {
	if c.Check != nil && c.Check.Kind != "" {
		return c.Check.Kind
	}
	return c.Kind
}

// mergeabilityPage accepts both a paginated "values" list and a "checks" list.
type mergeabilityPage struct {
	Values []MergeabilityCheck `json:"values"`
	Checks []MergeabilityCheck `json:"checks"`
	Next   string              `json:"next,omitempty"`
}

// maxMergeabilityPages guards against a "next" link that never terminates.
const maxMergeabilityPages = 20

// GetMergeabilityChecks simulates the merge checks for a pull request without
// merging it (GET .../pullrequests/{id}/mergeability/checks).
func (p *PullRequestService) GetMergeabilityChecks(ctx context.Context, workspace, repoSlug string, prID int) ([]MergeabilityCheck, error) {
	if workspace == "" || repoSlug == "" {
		return nil, NewValidationError("workspace and repository slug are required", "")
	}
	if prID <= 0 {
		return nil, NewValidationError("pull request ID must be positive", "")
	}

	endpoint := fmt.Sprintf("repositories/%s/%s/pullrequests/%d/mergeability/checks", workspace, repoSlug, prID)
	var checks []MergeabilityCheck
	for page := 0; endpoint != "" && page < maxMergeabilityPages; page++ {
		var raw json.RawMessage
		if err := p.client.GetJSON(ctx, endpoint, &raw); err != nil {
			return nil, err
		}
		var list []MergeabilityCheck
		if err := json.Unmarshal(raw, &list); err == nil {
			return append(checks, list...), nil
		}
		var pg mergeabilityPage
		if err := json.Unmarshal(raw, &pg); err != nil {
			return nil, fmt.Errorf("failed to parse mergeability checks: %w", err)
		}
		checks = append(checks, pg.Values...)
		checks = append(checks, pg.Checks...)
		endpoint = pg.Next
	}
	return checks, nil
}

// CommitStatus is a build/status report attached to a pull request's commits.
type CommitStatus struct {
	Key       string     `json:"key"`
	Name      string     `json:"name,omitempty"`
	State     string     `json:"state"`
	URL       string     `json:"url,omitempty"`
	CreatedOn *time.Time `json:"created_on,omitempty"`
	UpdatedOn *time.Time `json:"updated_on,omitempty"`
}

// GetPullRequestStatuses lists commit statuses (builds) for a pull request.
func (p *PullRequestService) GetPullRequestStatuses(ctx context.Context, workspace, repoSlug string, prID int) ([]CommitStatus, error) {
	if workspace == "" || repoSlug == "" {
		return nil, NewValidationError("workspace and repository slug are required", "")
	}
	if prID <= 0 {
		return nil, NewValidationError("pull request ID must be positive", "")
	}
	endpoint := fmt.Sprintf("repositories/%s/%s/pullrequests/%d/statuses", workspace, repoSlug, prID)
	var statuses []CommitStatus
	if err := p.client.Paginate(endpoint, nil).FetchAllTyped(ctx, &statuses); err != nil {
		return nil, err
	}
	return statuses, nil
}
