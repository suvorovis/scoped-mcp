package tools

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"scoped-mcp/mcp-jira/config"
)

const (
	AddCommentToolName    = "add_comment"
	UpdateCommentToolName = "update_comment"
)

type AddCommentInput struct {
	IssueKey string `json:"issue_key"`
	Body     string `json:"body"`
}

type AddCommentOutput struct {
	IssueKey string `json:"issue_key"`
	ID       string `json:"id"`
	URL      string `json:"url"`
}

type UpdateCommentInput struct {
	IssueKey  string `json:"issue_key"`
	CommentID string `json:"comment_id"`
	Body      string `json:"body"`
}

type UpdateCommentOutput struct {
	IssueKey string `json:"issue_key"`
	ID       string `json:"id"`
	URL      string `json:"url"`
}

func (t *Toolset) registerAddComment(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        AddCommentToolName,
		Description: AddCommentDescription(t.cfg),
		InputSchema: AddCommentInputSchema(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input AddCommentInput) (*mcp.CallToolResult, AddCommentOutput, error) {
		out, err := t.AddComment(ctx, input)
		return nil, out, err
	})
}

func (t *Toolset) AddComment(ctx context.Context, input AddCommentInput) (AddCommentOutput, error) {
	if err := t.checkIssueKey(paramIssueKey, input.IssueKey); err != nil {
		return AddCommentOutput{}, err
	}
	if isBlank(input.Body) {
		return AddCommentOutput{}, fmt.Errorf("%w: %s", ErrFieldRequired, paramBody)
	}
	comment, err := t.commenter.AddComment(ctx, input.IssueKey, input.Body)
	if err != nil {
		return AddCommentOutput{}, err
	}
	return AddCommentOutput{IssueKey: input.IssueKey, ID: comment.ID, URL: comment.URL}, nil
}

func (t *Toolset) registerUpdateComment(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        UpdateCommentToolName,
		Description: UpdateCommentDescription(t.cfg),
		InputSchema: UpdateCommentInputSchema(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input UpdateCommentInput) (*mcp.CallToolResult, UpdateCommentOutput, error) {
		out, err := t.UpdateComment(ctx, input)
		return nil, out, err
	})
}

func (t *Toolset) UpdateComment(ctx context.Context, input UpdateCommentInput) (UpdateCommentOutput, error) {
	if err := t.checkIssueKey(paramIssueKey, input.IssueKey); err != nil {
		return UpdateCommentOutput{}, err
	}
	if !config.IsValidCommentID(input.CommentID) {
		return UpdateCommentOutput{}, fmt.Errorf("%w: %s=%q", ErrCommentIDInvalid, paramCommentID, input.CommentID)
	}
	if isBlank(input.Body) {
		return UpdateCommentOutput{}, fmt.Errorf("%w: %s", ErrFieldRequired, paramBody)
	}
	comment, err := t.commentUpdater.UpdateComment(ctx, input.IssueKey, input.CommentID, input.Body)
	if err != nil {
		return UpdateCommentOutput{}, err
	}
	return UpdateCommentOutput{IssueKey: input.IssueKey, ID: comment.ID, URL: comment.URL}, nil
}
