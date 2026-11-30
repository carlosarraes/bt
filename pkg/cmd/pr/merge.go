package pr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/carlosarraes/bt/pkg/api"
	"github.com/carlosarraes/bt/pkg/output"
)

type MergeCmd struct {
	PRID         string `arg:"" help:"Pull request ID (number)"`
	Squash       bool   `help:"Squash commits when merging"`
	DeleteBranch bool   `help:"Delete source branch after merge"`
	Auto         bool   `help:"Automatically merge when checks pass"`
	Force        bool   `short:"f" help:"Skip confirmation prompt"`
	Explain      bool   `help:"Show which merge checks pass or fail without merging"`
	Message      string `short:"m" help:"Custom merge commit message"`
	Output       string `short:"o" help:"Output format (table, json, yaml)" enum:"table,json,yaml" default:"table"`
	NoColor      bool
	Workspace    string `help:"Bitbucket workspace (defaults to git remote or config)"`
	Repository   string `help:"Repository name (defaults to git remote)"`
	Out          io.Writer
}

func (cmd *MergeCmd) Run(ctx context.Context) error {
	prID, err := cmd.ParsePRID()
	if err != nil {
		return fmt.Errorf("invalid pull request ID '%s': %w", cmd.PRID, err)
	}

	prCtx, err := openPRContext(ctx, cmd.Output, cmd.NoColor, cmd.Workspace, cmd.Repository)
	if err != nil {
		return err
	}

	if cmd.Explain {
		report, err := buildMergeReport(ctx, prCtx.Client, prCtx.Workspace, prCtx.Repository, prID)
		if err != nil {
			return err
		}
		return cmd.outputReport(prCtx, report)
	}

	pr, err := prCtx.Client.PullRequests.GetPullRequest(ctx, prCtx.Workspace, prCtx.Repository, prID)
	if err != nil {
		return handlePullRequestAPIError(err)
	}

	if err := cmd.validateMergeability(pr); err != nil {
		return err
	}

	if !cmd.Force {
		if err := cmd.showConfirmationPrompt(pr); err != nil {
			return err
		}
	}

	mergeRequest := &api.PullRequestMerge{
		Type:              "pullrequest_merge",
		CloseSourceBranch: cmd.DeleteBranch,
	}

	if cmd.Squash {
		mergeRequest.MergeStrategy = "squash"
	}

	if cmd.Message != "" {
		mergeRequest.Message = cmd.Message
	}

	mergedPR, err := prCtx.Client.PullRequests.MergePullRequest(ctx, prCtx.Workspace, prCtx.Repository, prID, mergeRequest)
	if err != nil {
		return cmd.explainMergeFailure(ctx, prCtx, prID, err)
	}

	if cmd.DeleteBranch && !mergedPR.CloseSourceBranch {
		if err := cmd.deleteBranch(ctx, prCtx, pr); err != nil {
			fmt.Printf("Warning: Failed to delete source branch: %v\n", err)
		}
	}

	return cmd.formatOutput(prCtx, mergedPR)
}

func (cmd *MergeCmd) validateMergeability(pr *api.PullRequest) error {
	if pr.State != "OPEN" {
		return fmt.Errorf("pull request #%d is %s and cannot be merged", pr.ID, strings.ToLower(pr.State))
	}

	// TODO: Add more validation checks once we have access to PR status/checks

	return nil
}

func (cmd *MergeCmd) showConfirmationPrompt(pr *api.PullRequest) error {
	fmt.Printf("Are you sure you want to merge pull request #%d?\n", pr.ID)
	fmt.Printf("Title: %s\n", pr.Title)
	fmt.Printf("Author: %s\n", getUserDisplayName(pr.Author))
	fmt.Printf("Source: %s\n", getBranchName(pr.Source))
	fmt.Printf("Target: %s\n", getBranchName(pr.Destination))

	if cmd.Squash {
		fmt.Printf("Merge strategy: squash\n")
	} else {
		fmt.Printf("Merge strategy: merge commit\n")
	}

	if cmd.DeleteBranch {
		fmt.Printf("Source branch will be deleted after merge\n")
	}

	fmt.Print("\nContinue? (y/N): ")

	var response string
	if _, err := fmt.Scanln(&response); err != nil {
		return fmt.Errorf("failed to read user input: %w", err)
	}

	response = strings.ToLower(strings.TrimSpace(response))
	if response != "y" && response != "yes" {
		return fmt.Errorf("merge cancelled by user")
	}

	return nil
}

func (cmd *MergeCmd) deleteBranch(ctx context.Context, prCtx *PRContext, pr *api.PullRequest) error {
	if pr.Source == nil || pr.Source.Branch == nil {
		return fmt.Errorf("source branch information not available")
	}

	branchName := pr.Source.Branch.Name
	endpoint := fmt.Sprintf("repositories/%s/%s/refs/branches/%s", prCtx.Workspace, prCtx.Repository, branchName)

	resp, err := prCtx.Client.Delete(ctx, endpoint)
	if err != nil {
		return fmt.Errorf("failed to delete branch '%s': %w", branchName, err)
	}
	defer resp.Body.Close()

	return nil
}

func (cmd *MergeCmd) formatOutput(prCtx *PRContext, pr *api.PullRequest) error {
	switch cmd.Output {
	case "table":
		return cmd.formatTable(prCtx, pr)
	case "json":
		return prCtx.Formatter.Format(pr)
	case "yaml":
		return prCtx.Formatter.Format(pr)
	default:
		return fmt.Errorf("unsupported output format: %s", cmd.Output)
	}
}

func (cmd *MergeCmd) formatTable(prCtx *PRContext, pr *api.PullRequest) error {
	fmt.Printf("✓ Merged pull request #%d\n", pr.ID)
	fmt.Printf("Title: %s\n", pr.Title)

	if pr.MergeCommit != nil {
		fmt.Printf("Merge commit: %s\n", pr.MergeCommit.Hash)
	}

	if cmd.DeleteBranch {
		fmt.Printf("Source branch deleted: %s\n", getBranchName(pr.Source))
	}

	return nil
}

func (cmd *MergeCmd) outputReport(prCtx *PRContext, report *MergeReport) error {
	switch cmd.Output {
	case "json", "yaml":
		return prCtx.Formatter.Format(report)
	default:
		renderMergeReport(writerOrStdout(cmd.Out), report)
		return nil
	}
}

// explainMergeFailure attaches the merge-check report to a rejected merge. The
// merge is never retried; the report comes from read-only endpoints.
func (cmd *MergeCmd) explainMergeFailure(ctx context.Context, prCtx *PRContext, prID int, mergeErr error) error {
	baseErr := handleMergeAPIError(mergeErr)

	var bbErr *api.BitbucketError
	if !errors.As(mergeErr, &bbErr) || bbErr.Type != api.ErrorTypeValidation {
		return baseErr
	}

	report, err := buildMergeReport(ctx, prCtx.Client, prCtx.Workspace, prCtx.Repository, prID)
	if err != nil {
		return fmt.Errorf("%w\n(could not load merge checks: %v)", baseErr, err)
	}

	if cmd.Output == "json" || cmd.Output == "yaml" {
		if ferr := prCtx.Formatter.Format(report); ferr != nil {
			return fmt.Errorf("%w\n(could not format merge checks: %v)", baseErr, ferr)
		}
		return baseErr
	}

	var buf bytes.Buffer
	renderMergeReport(&buf, report)
	return fmt.Errorf("%w\n\n%s", baseErr, strings.TrimRight(buf.String(), "\n"))
}

func handleMergeAPIError(err error) error {
	var bitbucketErr *api.BitbucketError
	if errors.As(err, &bitbucketErr) {
		detail := mergeErrorDetail(bitbucketErr)
		switch bitbucketErr.StatusCode {
		case 404:
			return fmt.Errorf("pull request not found or repository not accessible")
		case 409:
			if detail == "" {
				return fmt.Errorf("pull request cannot be merged (conflicts or checks failed)")
			}
			return fmt.Errorf("pull request cannot be merged: %s", detail)
		case 422:
			return fmt.Errorf("pull request is not in a mergeable state")
		default:
			if detail == "" {
				detail = bitbucketErr.Message
			}
			return fmt.Errorf("merge failed: %s", detail)
		}
	}
	return fmt.Errorf("failed to merge pull request: %w", err)
}

// mergeErrorDetail returns Bitbucket's own explanation (message, detail and the
// structured error.data), skipping the generic text bt substitutes when the
// response body is not a Bitbucket error object.
func mergeErrorDetail(e *api.BitbucketError) string {
	var parts []string
	if e.Message != "" && !strings.HasPrefix(e.Message, "HTTP ") {
		parts = append(parts, e.Message)
	}
	if e.Detail != "" && e.Detail != e.Message && !strings.HasPrefix(e.Detail, "{") {
		parts = append(parts, e.Detail)
	}
	if len(e.Data) > 0 {
		if data, err := json.Marshal(e.Data); err == nil {
			parts = append(parts, "data: "+string(data))
		}
	}
	return output.StripControl(strings.Join(parts, "; "))
}

func getUserDisplayName(user *api.User) string {
	if user == nil {
		return "Unknown"
	}
	if user.DisplayName != "" {
		return user.DisplayName
	}
	return user.Username
}

func getBranchName(branch *api.PullRequestBranch) string {
	if branch == nil || branch.Branch == nil {
		return "Unknown"
	}
	return branch.Branch.Name
}

func (cmd *MergeCmd) ParsePRID() (int, error) {
	return ParsePRID(cmd.PRID)
}
