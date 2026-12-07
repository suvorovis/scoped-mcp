package tools

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"scoped-mcp/mcp-jira/config"
	"scoped-mcp/mcp-jira/jira"
)

const UpdateIssueToolName = "update_issue"

type UpdateIssueOutput struct {
	Key string `json:"key"`
	URL string `json:"url"`
}

func (t *Toolset) registerUpdateIssue(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        UpdateIssueToolName,
		Description: UpdateIssueDescription(t.cfg),
		InputSchema: UpdateIssueInputSchema(t.cfg),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, UpdateIssueOutput, error) {
		out, err := t.UpdateIssue(ctx, args)
		return nil, out, err
	})
}

func (t *Toolset) UpdateIssue(ctx context.Context, args map[string]any) (UpdateIssueOutput, error) {
	request, err := t.buildUpdateRequest(args)
	if err != nil {
		return UpdateIssueOutput{}, err
	}
	if err := t.updater.UpdateIssue(ctx, request); err != nil {
		return UpdateIssueOutput{}, err
	}
	return UpdateIssueOutput{Key: request.IssueKey, URL: jira.IssueURL(t.cfg.BaseURL, request.IssueKey)}, nil
}

func (t *Toolset) buildUpdateRequest(args map[string]any) (jira.UpdateRequest, error) {
	issueKey, err := baseParam(args, paramIssueKey)
	if err != nil {
		return jira.UpdateRequest{}, err
	}
	project, err := t.allowedIssueProject(paramIssueKey, issueKey)
	if err != nil {
		return jira.UpdateRequest{}, err
	}
	if key, found := firstDisallowedField(args, []string{paramIssueKey}, project.UpdateFields); found {
		return jira.UpdateRequest{}, fmt.Errorf("%w: %s: not in update_fields of project %s", ErrFieldNotAllowed, key, project.Key)
	}
	valuesByJiraID, clearedJiraIDs, err := t.parseUpdateFields(project, args)
	if err != nil {
		return jira.UpdateRequest{}, err
	}
	if len(valuesByJiraID) == 0 && len(clearedJiraIDs) == 0 {
		return jira.UpdateRequest{}, fmt.Errorf("%w: %s", ErrNoFieldsToUpdate, issueKey)
	}
	return jira.UpdateRequest{IssueKey: issueKey, ValuesByJiraID: valuesByJiraID, ClearedJiraIDs: clearedJiraIDs}, nil
}

type parsedUpdateField struct {
	jiraID  string
	value   jira.FieldValue
	cleared bool
}

func (t *Toolset) parseUpdateFields(project config.Project, args map[string]any) (map[string]jira.FieldValue, []string, error) {
	var valuesByJiraID map[string]jira.FieldValue
	var clearedJiraIDs []string
	for _, key := range project.UpdateFields {
		raw, present := args[key]
		if !present {
			continue
		}
		parsed, err := t.parseUpdateField(key, raw)
		if err != nil {
			return nil, nil, err
		}
		if parsed.cleared {
			clearedJiraIDs = append(clearedJiraIDs, parsed.jiraID)
			continue
		}
		if valuesByJiraID == nil {
			valuesByJiraID = make(map[string]jira.FieldValue)
		}
		valuesByJiraID[parsed.jiraID] = parsed.value
	}
	return valuesByJiraID, clearedJiraIDs, nil
}

func (t *Toolset) parseUpdateField(key string, raw any) (parsedUpdateField, error) {
	switch key {
	case paramSummary:
		return parseSummaryUpdate(raw)
	case paramAssignee:
		return parseAssigneeUpdate(raw)
	default:
		return t.parseConfiguredUpdateField(key, raw)
	}
}

func (t *Toolset) parseConfiguredUpdateField(key string, raw any) (parsedUpdateField, error) {
	field := t.cfg.Fields[key]
	if raw == nil {
		return parsedUpdateField{jiraID: field.Jira, cleared: true}, nil
	}
	value, err := t.fieldValue(key, field, raw)
	if err != nil {
		return parsedUpdateField{}, err
	}
	return parsedUpdateField{jiraID: field.Jira, value: value}, nil
}

func parseSummaryUpdate(raw any) (parsedUpdateField, error) {
	summary, err := nonBlankString(paramSummary, raw)
	if err != nil {
		return parsedUpdateField{}, err
	}
	return parsedUpdateField{jiraID: paramSummary, value: jira.FieldValue{Kind: config.KindText, Text: summary}}, nil
}

func parseAssigneeUpdate(raw any) (parsedUpdateField, error) {
	if raw == nil {
		return parsedUpdateField{jiraID: paramAssignee, cleared: true}, nil
	}
	username, err := nonBlankString(paramAssignee, raw)
	if err != nil {
		return parsedUpdateField{}, err
	}
	return parsedUpdateField{jiraID: paramAssignee, value: jira.FieldValue{Kind: config.KindName, Text: username}}, nil
}

func nonBlankString(param string, raw any) (string, error) {
	text, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%w: %s expects a string", ErrFieldValue, param)
	}
	if isBlank(text) {
		return "", fmt.Errorf("%w: %s", ErrFieldRequired, param)
	}
	return text, nil
}
