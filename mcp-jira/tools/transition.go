package tools

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const TransitionIssueToolName = "transition_issue"

type TransitionIssueInput struct {
	IssueKey string `json:"issue_key"`
	Status   string `json:"status"`
}

type TransitionIssueOutput struct {
	Key    string `json:"key"`
	Status string `json:"status"`
	URL    string `json:"url"`
}

func (t *Toolset) registerTransitionIssue(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        TransitionIssueToolName,
		Description: TransitionIssueDescription(t.cfg),
		InputSchema: TransitionIssueInputSchema(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input TransitionIssueInput) (*mcp.CallToolResult, TransitionIssueOutput, error) {
		out, err := t.TransitionIssue(ctx, input)
		return nil, out, err
	})
}

func (t *Toolset) TransitionIssue(ctx context.Context, input TransitionIssueInput) (TransitionIssueOutput, error) {
	project, err := t.allowedIssueProject(paramIssueKey, input.IssueKey)
	if err != nil {
		return TransitionIssueOutput{}, err
	}
	if !project.AllowTransitions {
		return TransitionIssueOutput{}, fmt.Errorf("%w: %q", ErrProjectNotAllowed, project.Key)
	}
	if isBlank(input.Status) {
		return TransitionIssueOutput{}, fmt.Errorf("%w: %s", ErrFieldRequired, paramStatus)
	}
	result, err := t.transitioner.TransitionIssue(ctx, input.IssueKey, input.Status)
	if err != nil {
		return TransitionIssueOutput{}, err
	}
	return TransitionIssueOutput{Key: result.Key, Status: result.Status, URL: result.URL}, nil
}
