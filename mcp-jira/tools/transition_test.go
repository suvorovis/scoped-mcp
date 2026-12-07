package tools_test

import (
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"scoped-mcp/mcp-jira/jira"
	"scoped-mcp/mcp-jira/jira/mocks"
	"scoped-mcp/mcp-jira/tools"
)

const (
	transitionIssueKey = "PROJ-7790"
	transitionIssueURL = "https://jira.example.com/browse/PROJ-7790"
)

var transitionedIssue = jira.TransitionResult{Key: transitionIssueKey, Status: "In Review", URL: transitionIssueURL}

func expectTransition(status string, result jira.TransitionResult, err error) func(transitioner *mocks.MockTransitioner) {
	return func(transitioner *mocks.MockTransitioner) {
		transitioner.EXPECT().TransitionIssue(gomock.Any(), transitionIssueKey, status).Return(result, err)
	}
}

func TestTransitionIssue(t *testing.T) {
	tests := []struct {
		name    string
		input   tools.TransitionIssueInput
		expect  func(transitioner *mocks.MockTransitioner)
		want    tools.TransitionIssueOutput
		wantErr error
	}{
		{
			name:   "переход задачи проекта с allow_transitions → key, status и url",
			input:  tools.TransitionIssueInput{IssueKey: transitionIssueKey, Status: "In Review"},
			expect: expectTransition("In Review", transitionedIssue, nil),
			want:   tools.TransitionIssueOutput{Key: transitionIssueKey, Status: "In Review", URL: transitionIssueURL},
		},
		{
			name:    "задача не на владельце токена → ErrIssueNotAssignedToSelf клиента как есть",
			input:   tools.TransitionIssueInput{IssueKey: transitionIssueKey, Status: "In Review"},
			expect:  expectTransition("In Review", jira.TransitionResult{}, jira.ErrIssueNotAssignedToSelf),
			wantErr: jira.ErrIssueNotAssignedToSelf,
		},
		{
			name:    "переход недоступен → ErrTransitionNotAvailable клиента как есть",
			input:   tools.TransitionIssueInput{IssueKey: transitionIssueKey, Status: "Done"},
			expect:  expectTransition("Done", jira.TransitionResult{}, jira.ErrTransitionNotAvailable),
			wantErr: jira.ErrTransitionNotAvailable,
		},
		{
			name:    "переход не подтверждён → ErrTransitionUnconfirmed клиента как есть",
			input:   tools.TransitionIssueInput{IssueKey: transitionIssueKey, Status: "In Review"},
			expect:  expectTransition("In Review", jira.TransitionResult{}, jira.ErrTransitionUnconfirmed),
			wantErr: jira.ErrTransitionUnconfirmed,
		},
		{
			name:    "ошибка клиента пробрасывается",
			input:   tools.TransitionIssueInput{IssueKey: transitionIssueKey, Status: "In Review"},
			expect:  expectTransition("In Review", jira.TransitionResult{}, jira.ErrUnauthorized),
			wantErr: jira.ErrUnauthorized,
		},

		{name: "задача проекта без allow_transitions", input: tools.TransitionIssueInput{IssueKey: "OTHER-1", Status: "In Review"}, wantErr: tools.ErrProjectNotAllowed},
		{name: "задача проекта не из конфига", input: tools.TransitionIssueInput{IssueKey: "SECRET-1", Status: "In Review"}, wantErr: tools.ErrIssueKeyInvalid},
		{name: "числовой ID задачи", input: tools.TransitionIssueInput{IssueKey: "10001", Status: "In Review"}, wantErr: tools.ErrIssueKeyInvalid},
		{name: "пустой ключ задачи", input: tools.TransitionIssueInput{Status: "In Review"}, wantErr: tools.ErrIssueKeyInvalid},
		{name: "пустой статус", input: tools.TransitionIssueInput{IssueKey: transitionIssueKey}, wantErr: tools.ErrFieldRequired},
		{name: "статус из пробелов", input: tools.TransitionIssueInput{IssueKey: transitionIssueKey, Status: " \t\n "}, wantErr: tools.ErrFieldRequired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			transitioner := mocks.NewMockTransitioner(ctrl)
			if tt.expect != nil {
				tt.expect(transitioner)
			}
			clients := mockClients(ctrl)
			clients.Transitioner = transitioner
			toolset := tools.New(clients, withTransitionIssue(), unusedConfigPath)

			got, err := toolset.TransitionIssue(t.Context(), tt.input)

			require.ErrorIs(t, err, tt.wantErr)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestTransitionIssueOverMCP(t *testing.T) {
	tests := []struct {
		name        string
		args        map[string]any
		expect      func(transitioner *mocks.MockTransitioner)
		wantJSON    string
		wantIsError bool
	}{
		{
			name:     "успех → key, status и url",
			args:     map[string]any{"issue_key": transitionIssueKey, "status": "In Review"},
			expect:   expectTransition("In Review", transitionedIssue, nil),
			wantJSON: `{"key":"PROJ-7790","status":"In Review","url":"https://jira.example.com/browse/PROJ-7790"}`,
		},
		{name: "без status → IsError", args: map[string]any{"issue_key": transitionIssueKey}, wantIsError: true},
		{name: "пустой status → IsError", args: map[string]any{"issue_key": transitionIssueKey, "status": ""}, wantIsError: true},
		{name: "status из пробелов → IsError", args: map[string]any{"issue_key": transitionIssueKey, "status": "  "}, wantIsError: true},
		{name: "status не строка → IsError", args: map[string]any{"issue_key": transitionIssueKey, "status": 11}, wantIsError: true},
		{name: "без issue_key → IsError", args: map[string]any{"status": "In Review"}, wantIsError: true},
		{name: "issue_key не по шаблону → IsError", args: map[string]any{"issue_key": "10001", "status": "In Review"}, wantIsError: true},
		{name: "проект без allow_transitions → IsError", args: map[string]any{"issue_key": "OTHER-1", "status": "In Review"}, wantIsError: true},
		{name: "проект не из конфига → IsError", args: map[string]any{"issue_key": "SECRET-1", "status": "In Review"}, wantIsError: true},
		{name: "лишний параметр resolution → IsError", args: map[string]any{"issue_key": transitionIssueKey, "status": "Done", "resolution": "Fixed"}, wantIsError: true},
		{
			name:        "ошибка клиента → IsError",
			args:        map[string]any{"issue_key": transitionIssueKey, "status": "In Review"},
			expect:      expectTransition("In Review", jira.TransitionResult{}, jira.ErrIssueNotAssignedToSelf),
			wantIsError: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			transitioner := mocks.NewMockTransitioner(ctrl)
			if tt.expect != nil {
				tt.expect(transitioner)
			}
			clients := mockClients(ctrl)
			clients.Transitioner = transitioner
			session := connectMCP(t, tools.New(clients, withTransitionIssue(), unusedConfigPath))

			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tools.TransitionIssueToolName, Arguments: tt.args})

			require.NoError(t, err)
			require.Equal(t, tt.wantIsError, result.IsError)
			if tt.wantIsError {
				require.NotEmpty(t, result.Content)
				return
			}
			structured, err := json.Marshal(result.StructuredContent)
			require.NoError(t, err)
			require.JSONEq(t, tt.wantJSON, string(structured))
		})
	}
}
