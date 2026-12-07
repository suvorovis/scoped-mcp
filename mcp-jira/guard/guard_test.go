package guard_test

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"scoped-mcp/mcp-jira/config"
	"scoped-mcp/mcp-jira/guard"
	"scoped-mcp/mcp-jira/guard/mocks"
)

var allowedConfig = config.Config{
	BaseURL: "https://jira.example.com",
	Tools:   config.Tools{CreateIssue: true},
	Fields: map[string]config.Field{
		"priority":  {Jira: "priority", Kind: config.KindName, Required: true},
		"epic_name": {Jira: "customfield_10203", Kind: config.KindText, Required: true},
		"epic_link": {Jira: "customfield_10201", Kind: config.KindIssueKey},
	},
	Projects: []config.Project{
		{Key: "PROJ", AssignToSelf: true, IssueTypes: []config.IssueType{
			{Name: "Epic", ID: "10000", Fields: []string{"priority", "epic_name"}},
			{Name: "Story", ID: "11203", Fields: []string{"priority", "epic_link"}},
		}},
		{Key: "OTHER", IssueTypes: []config.IssueType{{Name: "Task", ID: "3"}}},
		{Key: "SUPPORT"},
	},
}

const (
	issueURL      = "https://jira.example.com/rest/api/2/issue"
	tokenOwnerURL = "https://jira.example.com/rest/api/2/myself"
	epicBody      = `{"fields":{"project":{"key":"PROJ"},"issuetype":{"id":"10000"},"summary":"s","priority":{"name":"High"},"customfield_10203":"Epic name"}}`

	tokenOwnerBody = `{"name":"token.owner","displayName":"Token Owner"}`
)

func withBasePathJira() config.Config {
	cfg := allowedConfig
	cfg.BaseURL = "https://jira.example.com/jira"
	return cfg
}

func withoutAssignToSelf() config.Config {
	cfg := allowedConfig
	cfg.Projects = slices.Clone(cfg.Projects)
	for i := range cfg.Projects {
		cfg.Projects[i].AssignToSelf = false
	}
	return cfg
}

const (
	attachURL             = issueURL + "/PROJ-7790/attachments"
	attachBoundary        = "a1b2c3"
	attachContentType     = "multipart/form-data; boundary=" + attachBoundary
	attachMaxBytes        = 64
	reportDisposition     = `form-data; name="file"; filename="report.md"`
	octetStream           = "application/octet-stream"
	attachDelimiter       = "--" + attachBoundary + "\r\n"
	attachCloseDelimiter  = "\r\n--" + attachBoundary + "--\r\n"
	attachSecondDelimiter = "\r\n--" + attachBoundary + "\r\n"
)

func withAttachFiles() config.Config {
	cfg := allowedConfig
	cfg.Tools.AttachFiles = true
	cfg.Attachments = &config.Attachments{Dirs: []string{"/home/bot/out"}, Extensions: []string{".md", ".PNG"}, MaxBytes: attachMaxBytes}
	return cfg
}

func withCreateIssueDisabled() config.Config {
	cfg := withAttachFiles()
	cfg.Tools.CreateIssue = false
	return cfg
}

func withAttachFilesDisabled() config.Config {
	cfg := withAttachFiles()
	cfg.Tools.AttachFiles = false
	return cfg
}

func withAttachFilesButNoSection() config.Config {
	cfg := allowedConfig
	cfg.Tools.AttachFiles = true
	return cfg
}

func withAttachFilesAndBasePathJira() config.Config {
	cfg := withAttachFiles()
	cfg.BaseURL = withBasePathJira().BaseURL
	return cfg
}

func attachmentBody(t *testing.T, fileName, content string) string {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.SetBoundary(attachBoundary))
	part, err := writer.CreateFormFile("file", fileName)
	require.NoError(t, err)
	_, err = io.WriteString(part, content)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	return body.String()
}

func partHeaders(disposition, contentType string) string {
	headers := "Content-Disposition: " + disposition + "\r\n"
	if contentType != "" {
		headers += "Content-Type: " + contentType + "\r\n"
	}
	return headers
}

func rawPart(headers, content string) string {
	return headers + "\r\n" + content
}

func rawMultipartBody(parts ...string) string {
	return attachDelimiter + strings.Join(parts, attachSecondDelimiter) + attachCloseDelimiter
}

func attachmentRequest(t *testing.T, method, url, body string) *http.Request {
	t.Helper()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	request, err := http.NewRequestWithContext(t.Context(), method, url, bodyReader)
	require.NoError(t, err)
	request.Header = attachmentHeader()
	return request
}

func attachmentHeader() http.Header {
	return http.Header{"Content-Type": {attachContentType}, "X-Atlassian-Token": {"no-check"}}
}

func TestRoundTripAttachTarget(t *testing.T) {
	tests := []struct {
		name        string
		cfg         config.Config
		method      string
		url         string
		host        string
		wantAllowed bool
	}{
		{name: "POST вложения в задачу проекта из конфига", cfg: withAttachFiles(), method: http.MethodPost, url: attachURL, wantAllowed: true},
		{name: "задача второго проекта из конфига", cfg: withAttachFiles(), method: http.MethodPost, url: issueURL + "/OTHER-1/attachments", wantAllowed: true},
		{name: "base_url с путём", cfg: withAttachFilesAndBasePathJira(), method: http.MethodPost, url: "https://jira.example.com/jira/rest/api/2/issue/PROJ-7790/attachments", wantAllowed: true},
		{name: "заголовок Host совпадает с base_url", cfg: withAttachFiles(), method: http.MethodPost, url: attachURL, host: "jira.example.com", wantAllowed: true},
		{name: "включён только attach_files", cfg: withCreateIssueDisabled(), method: http.MethodPost, url: attachURL, wantAllowed: true},

		{name: "attach_files выключен и раздела attachments нет", cfg: allowedConfig, method: http.MethodPost, url: attachURL},
		{name: "раздел attachments есть, tools.attach_files выключен", cfg: withAttachFilesDisabled(), method: http.MethodPost, url: attachURL},
		{name: "tools.attach_files включён, раздела attachments нет", cfg: withAttachFilesButNoSection(), method: http.MethodPost, url: attachURL},
		{name: "задача проекта не из конфига", cfg: withAttachFiles(), method: http.MethodPost, url: issueURL + "/SECRET-1/attachments"},
		{name: "ключ строчными", cfg: withAttachFiles(), method: http.MethodPost, url: issueURL + "/proj-1/attachments"},
		{name: "ключ с нулевым номером", cfg: withAttachFiles(), method: http.MethodPost, url: issueURL + "/PROJ-0/attachments"},
		{name: "числовой ID задачи", cfg: withAttachFiles(), method: http.MethodPost, url: issueURL + "/10001/attachments"},
		{name: "пустой ключ", cfg: withAttachFiles(), method: http.MethodPost, url: issueURL + "//attachments"},
		{name: "лишний сегмент перед attachments", cfg: withAttachFiles(), method: http.MethodPost, url: issueURL + "/SECRET-1/x/PROJ-1/attachments"},
		{name: "путь конкретного вложения", cfg: withAttachFiles(), method: http.MethodPost, url: attachURL + "/1"},
		{name: "тело вложения на путь комментариев", cfg: withAllTools(), method: http.MethodPost, url: commentAPIURL},
		{name: "путь comment перед attachments", cfg: withAllTools(), method: http.MethodPost, url: issueURL + "/PROJ-7790/comment/attachments"},
		{name: "путь с завершающим слэшем", cfg: withAttachFiles(), method: http.MethodPost, url: attachURL + "/"},
		{name: "путь в процентной кодировке", cfg: withAttachFiles(), method: http.MethodPost, url: issueURL + "/PROJ-7790/%61ttachments"},
		{name: "путь без префикса base_url", cfg: withAttachFilesAndBasePathJira(), method: http.MethodPost, url: attachURL},
		{name: "метод PUT", cfg: withAttachFiles(), method: http.MethodPut, url: attachURL},
		{name: "метод GET", cfg: withAttachFiles(), method: http.MethodGet, url: attachURL},
		{name: "другой хост", cfg: withAttachFiles(), method: http.MethodPost, url: "https://evil.example.com/rest/api/2/issue/PROJ-7790/attachments"},
		{name: "заголовок Host другого хоста", cfg: withAttachFiles(), method: http.MethodPost, url: attachURL, host: "evil.example.com"},
		{name: "схема http", cfg: withAttachFiles(), method: http.MethodPost, url: "http://jira.example.com/rest/api/2/issue/PROJ-7790/attachments"},
		{name: "непустой query", cfg: withAttachFiles(), method: http.MethodPost, url: attachURL + "?x=1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := attachmentBody(t, "report.md", "# Отчёт")
			nextTransport := mocks.NewMockRoundTripper(gomock.NewController(t))
			if tt.wantAllowed {
				expectForwarded(t, nextTransport, tt.url, body)
			}
			guardTransport, err := guard.New(tt.cfg, nextTransport)
			require.NoError(t, err)
			request := attachmentRequest(t, tt.method, tt.url, body)
			if tt.host != "" {
				request.Host = tt.host
			}

			response, err := guardTransport.RoundTrip(request)

			requireOutcome(t, tt.wantAllowed, response, err)
		})
	}
}

func TestRoundTripAttachBody(t *testing.T) {
	reportBody := attachmentBody(t, "report.md", "# Отчёт")
	tests := []struct {
		name            string
		headerOverrides http.Header
		body            string
		wantAllowed     bool
	}{
		{name: "один файл с разрешённым расширением", body: reportBody, wantAllowed: true},
		{name: "последний суффикс .png против .PNG в конфиге", body: attachmentBody(t, "scheme.drawio.png", "png"), wantAllowed: true},
		{name: "имя файла кириллицей и с кавычками", body: attachmentBody(t, `отчёт "v2".md`, "x"), wantAllowed: true},
		{name: "содержимое ровно max_bytes", body: attachmentBody(t, "report.md", strings.Repeat("x", attachMaxBytes)), wantAllowed: true},
		{name: "пустой файл", body: attachmentBody(t, "report.md", ""), wantAllowed: true},

		{name: "без X-Atlassian-Token", headerOverrides: http.Header{"X-Atlassian-Token": nil}, body: reportBody},
		{name: "X-Atlassian-Token с другим значением", headerOverrides: http.Header{"X-Atlassian-Token": {"nocheck"}}, body: reportBody},
		{name: "X-Atlassian-Token дважды", headerOverrides: http.Header{"X-Atlassian-Token": {"no-check", "no-check"}}, body: reportBody},
		{name: "без Content-Type", headerOverrides: http.Header{"Content-Type": nil}, body: reportBody},
		{name: "Content-Type JSON", headerOverrides: http.Header{"Content-Type": {"application/json"}}, body: reportBody},
		{name: "Content-Type multipart/mixed", headerOverrides: http.Header{"Content-Type": {"multipart/mixed; boundary=" + attachBoundary}}, body: reportBody},
		{name: "Content-Type без boundary", headerOverrides: http.Header{"Content-Type": {"multipart/form-data"}}, body: reportBody},
		{name: "Content-Type с лишним параметром", headerOverrides: http.Header{"Content-Type": {attachContentType + "; charset=utf-8"}}, body: reportBody},
		{name: "Content-Type дважды", headerOverrides: http.Header{"Content-Type": {attachContentType, attachContentType}}, body: reportBody},
		{name: "boundary не совпадает с телом", headerOverrides: http.Header{"Content-Type": {"multipart/form-data; boundary=zzz"}}, body: reportBody},

		{name: "без тела", body: ""},
		{name: "тело не multipart", body: `{"fields":{}}`},
		{name: "содержимое больше max_bytes", body: attachmentBody(t, "report.md", strings.Repeat("x", attachMaxBytes+1))},
		{name: "тело больше max_bytes и 64 KiB оболочки", body: attachmentBody(t, "report.md", strings.Repeat("x", attachMaxBytes+guard.AttachmentEnvelopeBytes))},
		{name: "расширение не из конфига", body: attachmentBody(t, "run.sh", "x")},
		{name: "имя без расширения", body: attachmentBody(t, "README", "x")},
		{name: "пустое имя файла", body: attachmentBody(t, "", "x")},
		{name: "имя файла со слэшем", body: attachmentBody(t, "../report.md", "x")},
		{name: "имя файла с обратным слэшем", body: attachmentBody(t, `..\report.md`, "x")},
		{name: "поле не file", body: rawMultipartBody(rawPart(partHeaders(`form-data; name="upload"; filename="report.md"`, octetStream), "x"))},
		{name: "часть без filename", body: rawMultipartBody(rawPart(partHeaders(`form-data; name="file"`, octetStream), "x"))},
		{name: "filename* с другим расширением рядом с filename", body: rawMultipartBody(rawPart(partHeaders(reportDisposition+"; filename*=UTF-8''run.sh", octetStream), "x"))},
		{name: "filename* с разрешённым расширением рядом с filename", body: rawMultipartBody(rawPart(partHeaders(reportDisposition+"; filename*=UTF-8''other.md", octetStream), "x"))},
		{name: "Content-Disposition attachment", body: rawMultipartBody(rawPart(partHeaders(`attachment; name="file"; filename="report.md"`, octetStream), "x"))},
		{name: "часть с Content-Type text/plain", body: rawMultipartBody(rawPart(partHeaders(reportDisposition, "text/plain"), "x"))},
		{name: "часть без Content-Type", body: rawMultipartBody(rawPart(partHeaders(reportDisposition, ""), "x"))},
		{name: "часть с Content-Transfer-Encoding", body: rawMultipartBody(rawPart(partHeaders(reportDisposition, octetStream)+"Content-Transfer-Encoding: base64\r\n", "eA=="))},
		{name: "вторая часть", body: rawMultipartBody(rawPart(partHeaders(reportDisposition, octetStream), "x"), rawPart(partHeaders(reportDisposition, octetStream), "y"))},
		{name: "преамбула перед первой частью", body: "preamble\r\n" + reportBody},
		{name: "мусор после закрывающего разделителя", body: reportBody + "garbage"},
		{name: "нет закрывающего разделителя", body: attachDelimiter + rawPart(partHeaders(reportDisposition, octetStream), "x")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nextTransport := mocks.NewMockRoundTripper(gomock.NewController(t))
			if tt.wantAllowed {
				expectForwarded(t, nextTransport, attachURL, tt.body)
			}
			guardTransport, err := guard.New(withAttachFiles(), nextTransport)
			require.NoError(t, err)
			request := attachmentRequest(t, http.MethodPost, attachURL, tt.body)
			for key, values := range tt.headerOverrides {
				request.Header[key] = values
			}

			response, err := guardTransport.RoundTrip(request)

			requireOutcome(t, tt.wantAllowed, response, err)
		})
	}
}

const (
	commentAPIURL = issueURL + "/PROJ-7790/comment"
	commentBody   = `{"body":"h3. Итог\n*готово*"}`
)

func withAddComment() config.Config {
	cfg := allowedConfig
	cfg.Tools.AddComment = true
	return cfg
}

func withOnlyAddCommentEnabled() config.Config {
	cfg := withAddComment()
	cfg.Tools.CreateIssue = false
	return cfg
}

func withAddCommentAndBasePathJira() config.Config {
	cfg := withAddComment()
	cfg.BaseURL = withBasePathJira().BaseURL
	return cfg
}

func withAllTools() config.Config {
	cfg := withAttachFiles()
	cfg.Tools.AddComment = true
	cfg.Tools.UpdateComment = true
	cfg.Tools.LinkIssues = true
	cfg.IssueLinks = withLinkIssues().IssueLinks
	cfg.Tools.UpdateIssue = true
	cfg.Tools.TransitionIssue = true
	cfg.Projects = withUpdateIssue().Projects
	cfg.Projects[0].AllowTransitions = true
	return cfg
}

func jsonRequest(t *testing.T, method, url, body string) *http.Request {
	t.Helper()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	request, err := http.NewRequestWithContext(t.Context(), method, url, bodyReader)
	require.NoError(t, err)
	request.Header = jsonHeader()
	return request
}

func jsonHeader() http.Header {
	return http.Header{"Content-Type": {"application/json"}}
}

func TestRoundTripCommentTarget(t *testing.T) {
	tests := []struct {
		name        string
		cfg         config.Config
		method      string
		url         string
		host        string
		wantAllowed bool
	}{
		{name: "POST комментария к задаче проекта из конфига", cfg: withAddComment(), method: http.MethodPost, url: commentAPIURL, wantAllowed: true},
		{name: "задача второго проекта из конфига", cfg: withAddComment(), method: http.MethodPost, url: issueURL + "/OTHER-1/comment", wantAllowed: true},
		{name: "задача проекта без типов", cfg: withAddComment(), method: http.MethodPost, url: issueURL + "/SUPPORT-1/comment", wantAllowed: true},
		{name: "base_url с путём", cfg: withAddCommentAndBasePathJira(), method: http.MethodPost, url: "https://jira.example.com/jira/rest/api/2/issue/PROJ-7790/comment", wantAllowed: true},
		{name: "заголовок Host совпадает с base_url", cfg: withAddComment(), method: http.MethodPost, url: commentAPIURL, host: "jira.example.com", wantAllowed: true},
		{name: "включён только add_comment", cfg: withOnlyAddCommentEnabled(), method: http.MethodPost, url: commentAPIURL, wantAllowed: true},

		{name: "tools.add_comment выключен", cfg: withAttachFiles(), method: http.MethodPost, url: commentAPIURL},
		{name: "задача проекта не из конфига", cfg: withAddComment(), method: http.MethodPost, url: issueURL + "/SECRET-1/comment"},
		{name: "ключ строчными", cfg: withAddComment(), method: http.MethodPost, url: issueURL + "/proj-1/comment"},
		{name: "ключ с нулевым номером", cfg: withAddComment(), method: http.MethodPost, url: issueURL + "/PROJ-0/comment"},
		{name: "числовой ID задачи", cfg: withAddComment(), method: http.MethodPost, url: issueURL + "/10001/comment"},
		{name: "пустой ключ", cfg: withAddComment(), method: http.MethodPost, url: issueURL + "//comment"},
		{name: "лишний сегмент перед comment", cfg: withAddComment(), method: http.MethodPost, url: issueURL + "/SECRET-1/x/PROJ-1/comment"},
		{name: "путь конкретного комментария", cfg: withAddComment(), method: http.MethodPost, url: commentAPIURL + "/10100"},
		{name: "путь с завершающим слэшем", cfg: withAddComment(), method: http.MethodPost, url: commentAPIURL + "/"},
		{name: "путь attachments перед comment", cfg: withAllTools(), method: http.MethodPost, url: issueURL + "/PROJ-7790/attachments/comment"},
		{name: "путь comments во множественном числе", cfg: withAddComment(), method: http.MethodPost, url: commentAPIURL + "s"},
		{name: "путь в процентной кодировке", cfg: withAddComment(), method: http.MethodPost, url: issueURL + "/PROJ-7790/%63omment"},
		{name: "путь без префикса base_url", cfg: withAddCommentAndBasePathJira(), method: http.MethodPost, url: commentAPIURL},
		{name: "метод GET списка комментариев", cfg: withAddComment(), method: http.MethodGet, url: commentAPIURL},
		{name: "метод PUT комментария", cfg: withAddComment(), method: http.MethodPut, url: commentAPIURL + "/10100"},
		{name: "метод DELETE комментария", cfg: withAddComment(), method: http.MethodDelete, url: commentAPIURL + "/10100"},
		{name: "метод PUT", cfg: withAddComment(), method: http.MethodPut, url: commentAPIURL},
		{name: "другой хост", cfg: withAddComment(), method: http.MethodPost, url: "https://evil.example.com/rest/api/2/issue/PROJ-7790/comment"},
		{name: "заголовок Host другого хоста", cfg: withAddComment(), method: http.MethodPost, url: commentAPIURL, host: "evil.example.com"},
		{name: "схема http", cfg: withAddComment(), method: http.MethodPost, url: "http://jira.example.com/rest/api/2/issue/PROJ-7790/comment"},
		{name: "непустой query", cfg: withAddComment(), method: http.MethodPost, url: commentAPIURL + "?expand=renderedBody"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nextTransport := mocks.NewMockRoundTripper(gomock.NewController(t))
			if tt.wantAllowed {
				expectForwarded(t, nextTransport, tt.url, commentBody)
			}
			guardTransport, err := guard.New(tt.cfg, nextTransport)
			require.NoError(t, err)
			request := jsonRequest(t, tt.method, tt.url, commentBody)
			if tt.host != "" {
				request.Host = tt.host
			}

			response, err := guardTransport.RoundTrip(request)

			requireOutcome(t, tt.wantAllowed, response, err)
		})
	}
}

func TestRoundTripCommentBody(t *testing.T) {
	oversized := `{"body":"` + strings.Repeat("x", guard.MaxBodyBytes) + `"}`
	tests := []struct {
		name        string
		body        string
		wantAllowed bool
	}{
		{name: "текст в wiki markup", body: commentBody, wantAllowed: true},
		{name: "текст с пробелами по краям", body: `{"body":"  готово  "}`, wantAllowed: true},
		{name: "ключи с пробелами вокруг", body: `{ "body" : "готово" }`, wantAllowed: true},

		{name: "без тела", body: ""},
		{name: "невалидный JSON", body: `{"body":`},
		{name: "тело — массив", body: `[{"body":"x"}]`},
		{name: "тело — строка", body: `"x"`},
		{name: "мусор после JSON", body: commentBody + `{"visibility":{}}`},
		{name: "превышение размера", body: oversized},
		{name: "пустой объект", body: `{}`},
		{name: "visibility рядом с body", body: `{"body":"x","visibility":{"type":"role","value":"Administrators"}}`},
		{name: "properties рядом с body", body: `{"body":"x","properties":[{"key":"k","value":{}}]}`},
		{name: "лишний ключ рядом с body", body: `{"body":"x","author":{"name":"someone.else"}}`},
		{name: "без body", body: `{"visibility":{"type":"role","value":"Administrators"}}`},
		{name: "body повторяется", body: `{"body":"x","body":"y"}`},
		{name: "body числом", body: `{"body":1}`},
		{name: "body null", body: `{"body":null}`},
		{name: "body объектом", body: `{"body":{"text":"x"}}`},
		{name: "body пустой строкой", body: `{"body":""}`},
		{name: "body из пробелов", body: `{"body":" \n\t "}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nextTransport := mocks.NewMockRoundTripper(gomock.NewController(t))
			if tt.wantAllowed {
				expectForwarded(t, nextTransport, commentAPIURL, tt.body)
			}
			guardTransport, err := guard.New(withAddComment(), nextTransport)
			require.NoError(t, err)

			response, err := guardTransport.RoundTrip(jsonRequest(t, http.MethodPost, commentAPIURL, tt.body))

			requireOutcome(t, tt.wantAllowed, response, err)
		})
	}
}

const (
	commentItemURL       = commentAPIURL + "/10100"
	ownCommentAuthorBody = `{"id":"10100","author":{"name":"token.owner"},"body":"old"}`
)

func withUpdateComment() config.Config {
	cfg := allowedConfig
	cfg.Tools.UpdateComment = true
	return cfg
}

func withOnlyUpdateCommentEnabled() config.Config {
	cfg := withoutAssignToSelf()
	cfg.Tools.CreateIssue = false
	cfg.Tools.UpdateComment = true
	return cfg
}

func withUpdateCommentAndBasePathJira() config.Config {
	cfg := withUpdateComment()
	cfg.BaseURL = withBasePathJira().BaseURL
	return cfg
}

func TestRoundTripCommentLookupTarget(t *testing.T) {
	tests := []struct {
		name        string
		cfg         config.Config
		method      string
		url         string
		host        string
		body        io.Reader
		wantAllowed bool
	}{
		{name: "GET комментария задачи проекта из конфига", cfg: withUpdateComment(), method: http.MethodGet, url: commentItemURL, wantAllowed: true},
		{name: "задача второго проекта из конфига", cfg: withUpdateComment(), method: http.MethodGet, url: issueURL + "/OTHER-1/comment/1", wantAllowed: true},
		{name: "задача проекта без типов", cfg: withUpdateComment(), method: http.MethodGet, url: issueURL + "/SUPPORT-1/comment/999", wantAllowed: true},
		{name: "base_url с путём", cfg: withUpdateCommentAndBasePathJira(), method: http.MethodGet, url: "https://jira.example.com/jira/rest/api/2/issue/PROJ-7790/comment/10100", wantAllowed: true},
		{name: "заголовок Host совпадает с base_url", cfg: withUpdateComment(), method: http.MethodGet, url: commentItemURL, host: "jira.example.com", wantAllowed: true},
		{name: "включён только update_comment", cfg: withOnlyUpdateCommentEnabled(), method: http.MethodGet, url: commentItemURL, wantAllowed: true},
		{name: "GET с http.NoBody", cfg: withUpdateComment(), method: http.MethodGet, url: commentItemURL, body: http.NoBody, wantAllowed: true},

		{name: "tools.update_comment выключен при включённом add_comment", cfg: withAddComment(), method: http.MethodGet, url: commentItemURL},
		{name: "GET с телом", cfg: withUpdateComment(), method: http.MethodGet, url: commentItemURL, body: strings.NewReader(`{}`)},
		{name: "задача проекта не из конфига", cfg: withUpdateComment(), method: http.MethodGet, url: issueURL + "/SECRET-1/comment/10100"},
		{name: "ключ строчными", cfg: withUpdateComment(), method: http.MethodGet, url: issueURL + "/proj-1/comment/10100"},
		{name: "ключ с нулевым номером", cfg: withUpdateComment(), method: http.MethodGet, url: issueURL + "/PROJ-0/comment/10100"},
		{name: "числовой ID задачи", cfg: withUpdateComment(), method: http.MethodGet, url: issueURL + "/10001/comment/10100"},
		{name: "список комментариев без ID", cfg: withUpdateComment(), method: http.MethodGet, url: commentAPIURL},
		{name: "пустой ID комментария", cfg: withUpdateComment(), method: http.MethodGet, url: commentAPIURL + "/"},
		{name: "нулевой ID комментария", cfg: withUpdateComment(), method: http.MethodGet, url: commentAPIURL + "/0"},
		{name: "ID комментария с ведущим нулём", cfg: withUpdateComment(), method: http.MethodGet, url: commentAPIURL + "/01"},
		{name: "нечисловой ID комментария", cfg: withUpdateComment(), method: http.MethodGet, url: commentAPIURL + "/abc"},
		{name: "завершающий слэш после ID", cfg: withUpdateComment(), method: http.MethodGet, url: commentItemURL + "/"},
		{name: "подресурс после ID", cfg: withUpdateComment(), method: http.MethodGet, url: commentItemURL + "/properties"},
		{name: "метод DELETE комментария", cfg: withUpdateComment(), method: http.MethodDelete, url: commentItemURL},
		{name: "метод POST комментария с ID", cfg: withUpdateComment(), method: http.MethodPost, url: commentItemURL},
		{name: "метод PATCH комментария", cfg: withUpdateComment(), method: http.MethodPatch, url: commentItemURL},
		{name: "путь в процентной кодировке", cfg: withUpdateComment(), method: http.MethodGet, url: commentAPIURL + "/10%3100"},
		{name: "путь без префикса base_url", cfg: withUpdateCommentAndBasePathJira(), method: http.MethodGet, url: commentItemURL},
		{name: "другой хост", cfg: withUpdateComment(), method: http.MethodGet, url: "https://evil.example.com/rest/api/2/issue/PROJ-7790/comment/10100"},
		{name: "заголовок Host другого хоста", cfg: withUpdateComment(), method: http.MethodGet, url: commentItemURL, host: "evil.example.com"},
		{name: "схема http", cfg: withUpdateComment(), method: http.MethodGet, url: "http://jira.example.com/rest/api/2/issue/PROJ-7790/comment/10100"},
		{name: "непустой query", cfg: withUpdateComment(), method: http.MethodGet, url: commentItemURL + "?expand=renderedBody"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			nextTransport := mocks.NewMockRoundTripper(ctrl)
			if tt.wantAllowed {
				expectForwardedGet(t, nextTransport, tt.url, http.StatusOK, lookupResponseBody(ctrl, ownCommentAuthorBody, nil))
			}
			guardTransport, err := guard.New(tt.cfg, nextTransport)
			require.NoError(t, err)
			request, err := http.NewRequestWithContext(t.Context(), tt.method, tt.url, tt.body)
			require.NoError(t, err)
			if tt.host != "" {
				request.Host = tt.host
			}

			response, err := guardTransport.RoundTrip(request)

			if !tt.wantAllowed {
				requireForbidden(t, response, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, response.StatusCode)
			require.JSONEq(t, ownCommentAuthorBody, readAll(t, response.Body))
			require.NoError(t, response.Body.Close())
		})
	}
}

func TestRoundTripUpdateCommentAfterAuthorLookup(t *testing.T) {
	errBodyRead := errors.New("connection reset while reading comment")
	oversizedCommentResponse := `{"id":"10100","author":{"name":"token.owner"},"body":"` + strings.Repeat("x", guard.MaxBodyBytes) + `"}`
	oversizedUpdateBody := `{"body":"` + strings.Repeat("x", guard.MaxBodyBytes) + `"}`
	tests := []struct {
		name           string
		cfg            func() config.Config
		skipOwner      bool
		skipComment    bool
		commentStatus  int
		commentResp    string
		commentReadErr error
		wantLookupErr  error
		putURL         string
		putBody        string
		wantAllowed    bool
	}{
		{
			name:          "свой комментарий → PUT пропускается",
			commentStatus: http.StatusOK, commentResp: ownCommentAuthorBody,
			putURL: commentItemURL, putBody: commentBody,
			wantAllowed: true,
		},
		{
			name:          "base_url с путём → GET и PUT с префиксом пропускаются",
			cfg:           withUpdateCommentAndBasePathJira,
			commentStatus: http.StatusOK, commentResp: ownCommentAuthorBody,
			putURL: "https://jira.example.com/jira/rest/api/2/issue/PROJ-7790/comment/10100", putBody: commentBody,
			wantAllowed: true,
		},
		{
			name:          "включён только update_comment",
			cfg:           withOnlyUpdateCommentEnabled,
			commentStatus: http.StatusOK, commentResp: ownCommentAuthorBody,
			putURL: commentItemURL, putBody: commentBody,
			wantAllowed: true,
		},

		{
			name:          "PUT до запроса владельца токена отклонён",
			skipOwner:     true,
			commentStatus: http.StatusOK, commentResp: ownCommentAuthorBody,
			putURL: commentItemURL, putBody: commentBody,
		},
		{
			name:        "PUT до запроса автора комментария отклонён",
			skipComment: true,
			putURL:      commentItemURL, putBody: commentBody,
		},
		{
			name:          "чужой комментарий → PUT отклонён",
			commentStatus: http.StatusOK, commentResp: `{"id":"10100","author":{"name":"someone.else"}}`,
			putURL: commentItemURL, putBody: commentBody,
		},
		{
			name:          "проверен один ID, PUT на другой ID той же задачи отклонён",
			commentStatus: http.StatusOK, commentResp: ownCommentAuthorBody,
			putURL: commentAPIURL + "/10101", putBody: commentBody,
		},
		{
			name:          "проверен ID одной задачи, PUT на тот же ID другой задачи отклонён",
			commentStatus: http.StatusOK, commentResp: ownCommentAuthorBody,
			putURL: issueURL + "/OTHER-1/comment/10100", putBody: commentBody,
		},
		{
			name:          "GET комментария вернул 404 → автор не запомнен, PUT отклонён",
			commentStatus: http.StatusNotFound, commentResp: `{"errorMessages":["Comment not found"]}`,
			putURL: commentItemURL, putBody: commentBody,
		},
		{
			name:          "GET комментария вернул 500 → автор не запомнен, PUT отклонён",
			commentStatus: http.StatusInternalServerError, commentResp: ownCommentAuthorBody,
			putURL: commentItemURL, putBody: commentBody,
		},
		{
			name:          "ответ комментария без author.name → PUT отклонён",
			commentStatus: http.StatusOK, commentResp: `{"id":"10100","author":{}}`,
			putURL: commentItemURL, putBody: commentBody,
		},
		{
			name:          "ответ комментария не JSON → PUT отклонён",
			commentStatus: http.StatusOK, commentResp: `<html>login</html>`,
			putURL: commentItemURL, putBody: commentBody,
		},
		{
			name:          "ответ комментария больше 1 MiB → ErrCommentAuthorResponse, PUT отклонён",
			commentStatus: http.StatusOK, commentResp: oversizedCommentResponse,
			wantLookupErr: guard.ErrCommentAuthorResponse,
			putURL:        commentItemURL, putBody: commentBody,
		},
		{
			name:          "ответ комментария не читается → ErrCommentAuthorResponse, PUT отклонён",
			commentStatus: http.StatusOK, commentReadErr: errBodyRead,
			wantLookupErr: guard.ErrCommentAuthorResponse,
			putURL:        commentItemURL, putBody: commentBody,
		},
		{
			name:        "tools.update_comment выключен → PUT отклонён даже при известном владельце",
			cfg:         withAddComment,
			skipComment: true,
			putURL:      commentItemURL, putBody: commentBody,
		},
		{
			name:          "PUT с visibility рядом с body отклонён",
			commentStatus: http.StatusOK, commentResp: ownCommentAuthorBody,
			putURL: commentItemURL, putBody: `{"body":"x","visibility":{"type":"role","value":"Administrators"}}`,
		},
		{
			name:          "PUT с properties рядом с body отклонён",
			commentStatus: http.StatusOK, commentResp: ownCommentAuthorBody,
			putURL: commentItemURL, putBody: `{"body":"x","properties":[{"key":"k","value":{}}]}`,
		},
		{
			name:          "PUT с пустым body отклонён",
			commentStatus: http.StatusOK, commentResp: ownCommentAuthorBody,
			putURL: commentItemURL, putBody: `{"body":""}`,
		},
		{
			name:          "PUT с пробельным body отклонён",
			commentStatus: http.StatusOK, commentResp: ownCommentAuthorBody,
			putURL: commentItemURL, putBody: `{"body":" \n\t "}`,
		},
		{
			name:          "PUT без тела отклонён",
			commentStatus: http.StatusOK, commentResp: ownCommentAuthorBody,
			putURL: commentItemURL, putBody: "",
		},
		{
			name:          "PUT с телом больше MaxBodyBytes отклонён",
			commentStatus: http.StatusOK, commentResp: ownCommentAuthorBody,
			putURL: commentItemURL, putBody: oversizedUpdateBody,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			nextTransport := mocks.NewMockRoundTripper(ctrl)
			cfg := withUpdateComment()
			if tt.cfg != nil {
				cfg = tt.cfg()
			}
			basePrefix := cfg.BaseURL + "/rest/api/2"
			guardTransport, err := guard.New(cfg, nextTransport)
			require.NoError(t, err)

			if !tt.skipOwner {
				ownerURL := basePrefix + "/myself"
				expectForwardedGet(t, nextTransport, ownerURL, http.StatusOK, lookupResponseBody(ctrl, tokenOwnerBody, nil))
				ownerReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ownerURL, nil)
				require.NoError(t, err)
				ownerResp, err := guardTransport.RoundTrip(ownerReq)
				require.NoError(t, err)
				require.NoError(t, ownerResp.Body.Close())
			}

			if !tt.skipComment {
				lookupURL := basePrefix + "/issue/PROJ-7790/comment/10100"
				expectForwardedGet(t, nextTransport, lookupURL, tt.commentStatus, lookupResponseBody(ctrl, tt.commentResp, tt.commentReadErr))
				commentReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, lookupURL, nil)
				require.NoError(t, err)
				commentResp, err := guardTransport.RoundTrip(commentReq)
				if tt.wantLookupErr != nil {
					require.ErrorIs(t, err, tt.wantLookupErr)
					require.Nil(t, commentResp)
				} else {
					require.NoError(t, err)
					require.Equal(t, tt.commentStatus, commentResp.StatusCode)
					require.Equal(t, tt.commentResp, readAll(t, commentResp.Body))
					require.NoError(t, commentResp.Body.Close())
				}
			}

			if tt.wantAllowed {
				expectForwarded(t, nextTransport, tt.putURL, tt.putBody)
			}
			response, err := guardTransport.RoundTrip(jsonRequest(t, http.MethodPut, tt.putURL, tt.putBody))

			requireOutcome(t, tt.wantAllowed, response, err)
		})
	}
}

const (
	issueLinkURL     = "https://jira.example.com/rest/api/2/issueLink"
	blocksTypeRef    = `{"name":"Blocks"}`
	proj7790Ref      = `{"key":"PROJ-7790"}`
	proj7791Ref      = `{"key":"PROJ-7791"}`
	duplicateTypeRef = `{"name":"Duplicate"}`
	secretIssueRef   = `{"key":"SECRET-1"}`
)

var blocksLinkBody = linkBody(blocksTypeRef, proj7790Ref, proj7791Ref)

func withLinkIssues() config.Config {
	cfg := allowedConfig
	cfg.Tools.LinkIssues = true
	cfg.IssueLinks = []config.IssueLink{
		{Relation: "blocks", Type: "Blocks", Direction: config.LinkOutward},
		{Relation: "is blocked by", Type: "Blocks", Direction: config.LinkInward},
		{Relation: "relates to", Type: "Relates", Direction: config.LinkOutward},
	}
	return cfg
}

func withOnlyLinkIssuesEnabled() config.Config {
	cfg := withLinkIssues()
	cfg.Tools.CreateIssue = false
	return cfg
}

func withLinkIssuesAndBasePathJira() config.Config {
	cfg := withLinkIssues()
	cfg.BaseURL = withBasePathJira().BaseURL
	return cfg
}

func withLinkIssuesWithoutIssueLinks() config.Config {
	cfg := allowedConfig
	cfg.Tools.LinkIssues = true
	return cfg
}

func linkBody(linkType, inwardIssue, outwardIssue string) string {
	return jsonObject(linkTypeMember(linkType), inwardIssueMember(inwardIssue), outwardIssueMember(outwardIssue))
}

func jsonObject(members ...string) string {
	return "{" + strings.Join(members, ",") + "}"
}

func linkTypeMember(linkType string) string {
	return `"type":` + linkType
}

func inwardIssueMember(inwardIssue string) string {
	return `"inwardIssue":` + inwardIssue
}

func outwardIssueMember(outwardIssue string) string {
	return `"outwardIssue":` + outwardIssue
}

func TestRoundTripIssueLinkTarget(t *testing.T) {
	tests := []struct {
		name        string
		cfg         config.Config
		method      string
		url         string
		host        string
		wantAllowed bool
	}{
		{name: "POST связи при tools.link_issues", cfg: withLinkIssues(), method: http.MethodPost, url: issueLinkURL, wantAllowed: true},
		{name: "base_url с путём", cfg: withLinkIssuesAndBasePathJira(), method: http.MethodPost, url: "https://jira.example.com/jira/rest/api/2/issueLink", wantAllowed: true},
		{name: "заголовок Host совпадает с base_url", cfg: withLinkIssues(), method: http.MethodPost, url: issueLinkURL, host: "jira.example.com", wantAllowed: true},
		{name: "включён только link_issues", cfg: withOnlyLinkIssuesEnabled(), method: http.MethodPost, url: issueLinkURL, wantAllowed: true},

		{name: "tools.link_issues выключен", cfg: allowedConfig, method: http.MethodPost, url: issueLinkURL},
		{name: "tools.link_issues включён, раздела issue_links нет", cfg: withLinkIssuesWithoutIssueLinks(), method: http.MethodPost, url: issueLinkURL},
		{name: "путь конкретной связи", cfg: withLinkIssues(), method: http.MethodPost, url: issueLinkURL + "/10200"},
		{name: "метод GET связи", cfg: withLinkIssues(), method: http.MethodGet, url: issueLinkURL + "/10200"},
		{name: "метод DELETE связи", cfg: withLinkIssues(), method: http.MethodDelete, url: issueLinkURL + "/10200"},
		{name: "метод GET", cfg: withLinkIssues(), method: http.MethodGet, url: issueLinkURL},
		{name: "метод PUT", cfg: withLinkIssues(), method: http.MethodPut, url: issueLinkURL},
		{name: "путь issueLinkType", cfg: withLinkIssues(), method: http.MethodPost, url: "https://jira.example.com/rest/api/2/issueLinkType"},
		{name: "путь с завершающим слэшем", cfg: withLinkIssues(), method: http.MethodPost, url: issueLinkURL + "/"},
		{name: "путь в процентной кодировке", cfg: withLinkIssues(), method: http.MethodPost, url: "https://jira.example.com/rest/api/2/issue%4Cink"},
		{name: "путь без префикса base_url", cfg: withLinkIssuesAndBasePathJira(), method: http.MethodPost, url: issueLinkURL},
		{name: "тело связи на путь создания задачи", cfg: withLinkIssues(), method: http.MethodPost, url: issueURL},
		{name: "тело связи на путь комментариев", cfg: withAllTools(), method: http.MethodPost, url: commentAPIURL},
		{name: "другой хост", cfg: withLinkIssues(), method: http.MethodPost, url: "https://evil.example.com/rest/api/2/issueLink"},
		{name: "заголовок Host другого хоста", cfg: withLinkIssues(), method: http.MethodPost, url: issueLinkURL, host: "evil.example.com"},
		{name: "схема http", cfg: withLinkIssues(), method: http.MethodPost, url: "http://jira.example.com/rest/api/2/issueLink"},
		{name: "непустой query", cfg: withLinkIssues(), method: http.MethodPost, url: issueLinkURL + "?x=1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nextTransport := mocks.NewMockRoundTripper(gomock.NewController(t))
			if tt.wantAllowed {
				expectForwarded(t, nextTransport, tt.url, blocksLinkBody)
			}
			guardTransport, err := guard.New(tt.cfg, nextTransport)
			require.NoError(t, err)
			request := jsonRequest(t, tt.method, tt.url, blocksLinkBody)
			if tt.host != "" {
				request.Host = tt.host
			}

			response, err := guardTransport.RoundTrip(request)

			requireOutcome(t, tt.wantAllowed, response, err)
		})
	}
}

func TestRoundTripIssueLinkBody(t *testing.T) {
	oversized := linkBody(`{"name":"`+strings.Repeat("x", guard.MaxBodyBytes)+`"}`, proj7790Ref, proj7791Ref)
	tests := []struct {
		name        string
		body        string
		wantAllowed bool
	}{
		{name: "связь Blocks между задачами проекта из конфига", body: blocksLinkBody, wantAllowed: true},
		{name: "тип Relates", body: linkBody(`{"name":"Relates"}`, proj7790Ref, proj7791Ref), wantAllowed: true},
		{name: "задачи разных проектов", body: linkBody(blocksTypeRef, `{"key":"OTHER-1"}`, proj7790Ref), wantAllowed: true},
		{name: "задачи поменяны местами", body: linkBody(blocksTypeRef, proj7791Ref, proj7790Ref), wantAllowed: true},
		{name: "пробелы между токенами JSON", body: `{ "type" : ` + blocksTypeRef + ` , "inwardIssue" : ` + proj7790Ref + ` , "outwardIssue" : ` + proj7791Ref + ` }`, wantAllowed: true},

		{name: "без тела", body: ""},
		{name: "невалидный JSON", body: `{"type":`},
		{name: "тело — массив", body: "[" + blocksLinkBody + "]"},
		{name: "мусор после JSON", body: blocksLinkBody + `{"comment":{}}`},
		{name: "превышение размера", body: oversized},
		{name: "пустой объект", body: `{}`},
		{name: "без type", body: jsonObject(inwardIssueMember(proj7790Ref), outwardIssueMember(proj7791Ref))},
		{name: "без inwardIssue", body: jsonObject(linkTypeMember(blocksTypeRef), outwardIssueMember(proj7791Ref))},
		{name: "без outwardIssue", body: jsonObject(linkTypeMember(blocksTypeRef), inwardIssueMember(proj7790Ref))},
		{name: "comment рядом с тремя ключами", body: jsonObject(linkTypeMember(blocksTypeRef), inwardIssueMember(proj7790Ref), outwardIssueMember(proj7791Ref), `"comment":{"body":"x"}`)},
		{name: "лишний ключ", body: jsonObject(linkTypeMember(blocksTypeRef), inwardIssueMember(proj7790Ref), outwardIssueMember(proj7791Ref), `"id":"10200"`)},
		{name: "type повторяется", body: jsonObject(linkTypeMember(duplicateTypeRef), linkTypeMember(blocksTypeRef), inwardIssueMember(proj7790Ref), outwardIssueMember(proj7791Ref))},
		{name: "type строкой", body: linkBody(`"Blocks"`, proj7790Ref, proj7791Ref)},
		{name: "type по id", body: linkBody(`{"id":"10000"}`, proj7790Ref, proj7791Ref)},
		{name: "type с id рядом с name", body: linkBody(`{"name":"Blocks","id":"10000"}`, proj7790Ref, proj7791Ref)},
		{name: "name в type повторяется", body: linkBody(`{"name":"Duplicate","name":"Blocks"}`, proj7790Ref, proj7791Ref)},
		{name: "name в type числом", body: linkBody(`{"name":1}`, proj7790Ref, proj7791Ref)},
		{name: "тип не из конфига", body: linkBody(duplicateTypeRef, proj7790Ref, proj7791Ref)},
		{name: "тип в другом регистре", body: linkBody(`{"name":"blocks"}`, proj7790Ref, proj7791Ref)},
		{name: "тип фразой relation", body: linkBody(`{"name":"is blocked by"}`, proj7790Ref, proj7791Ref)},
		{name: "inwardIssue строкой", body: linkBody(blocksTypeRef, `"PROJ-7790"`, proj7791Ref)},
		{name: "inwardIssue по id", body: linkBody(blocksTypeRef, `{"id":"10001"}`, proj7791Ref)},
		{name: "inwardIssue с id рядом с key", body: linkBody(blocksTypeRef, `{"key":"PROJ-7790","id":"10001"}`, proj7791Ref)},
		{name: "key в inwardIssue повторяется", body: linkBody(blocksTypeRef, `{"key":"SECRET-1","key":"PROJ-7790"}`, proj7791Ref)},
		{name: "key в inwardIssue числом", body: linkBody(blocksTypeRef, `{"key":7790}`, proj7791Ref)},
		{name: "inwardIssue чужого проекта", body: linkBody(blocksTypeRef, secretIssueRef, proj7791Ref)},
		{name: "outwardIssue чужого проекта", body: linkBody(blocksTypeRef, proj7790Ref, secretIssueRef)},
		{name: "ключ строчными", body: linkBody(blocksTypeRef, `{"key":"proj-7790"}`, proj7791Ref)},
		{name: "ключ с нулевым номером", body: linkBody(blocksTypeRef, proj7790Ref, `{"key":"PROJ-0"}`)},
		{name: "числовой ID задачи в outwardIssue", body: linkBody(blocksTypeRef, proj7790Ref, `{"key":"10001"}`)},
		{name: "одна и та же задача с обеих сторон", body: linkBody(blocksTypeRef, proj7790Ref, proj7790Ref)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nextTransport := mocks.NewMockRoundTripper(gomock.NewController(t))
			if tt.wantAllowed {
				expectForwarded(t, nextTransport, issueLinkURL, tt.body)
			}
			guardTransport, err := guard.New(withLinkIssues(), nextTransport)
			require.NoError(t, err)

			response, err := guardTransport.RoundTrip(jsonRequest(t, http.MethodPost, issueLinkURL, tt.body))

			requireOutcome(t, tt.wantAllowed, response, err)
		})
	}
}

const (
	updateIssueURL    = issueURL + "/PROJ-7790"
	epicLinkBody      = `{"fields":{"customfield_10201":"PROJ-7630"}}`
	clearEpicLinkBody = `{"fields":{"customfield_10201":null}}`
)

func withUpdateIssue() config.Config {
	cfg := allowedConfig
	cfg.Tools.UpdateIssue = true
	cfg.Projects = slices.Clone(cfg.Projects)
	cfg.Projects[0].UpdateFields = []string{"epic_link"}
	return cfg
}

func withOnlyUpdateIssueEnabled() config.Config {
	cfg := withUpdateIssue()
	cfg.Tools.CreateIssue = false
	return cfg
}

func withUpdateIssueAndBasePathJira() config.Config {
	cfg := withUpdateIssue()
	cfg.BaseURL = withBasePathJira().BaseURL
	return cfg
}

func withUpdateIssueWithSummary() config.Config {
	cfg := withUpdateIssue()
	cfg.Projects[0].UpdateFields = []string{config.SummaryField, "epic_link"}
	cfg.Projects[1].UpdateFields = []string{"priority"}
	return cfg
}

func withUpdateIssueWithoutUpdateFields() config.Config {
	cfg := allowedConfig
	cfg.Tools.UpdateIssue = true
	return cfg
}

func TestRoundTripUpdateIssueTarget(t *testing.T) {
	tests := []struct {
		name        string
		cfg         config.Config
		method      string
		url         string
		host        string
		wantAllowed bool
	}{
		{name: "PUT задачи проекта с update_fields", cfg: withUpdateIssue(), method: http.MethodPut, url: updateIssueURL, wantAllowed: true},
		{name: "base_url с путём", cfg: withUpdateIssueAndBasePathJira(), method: http.MethodPut, url: "https://jira.example.com/jira/rest/api/2/issue/PROJ-7790", wantAllowed: true},
		{name: "заголовок Host совпадает с base_url", cfg: withUpdateIssue(), method: http.MethodPut, url: updateIssueURL, host: "jira.example.com", wantAllowed: true},
		{name: "включён только update_issue", cfg: withOnlyUpdateIssueEnabled(), method: http.MethodPut, url: updateIssueURL, wantAllowed: true},
		{name: "включены все инструменты", cfg: withAllTools(), method: http.MethodPut, url: updateIssueURL, wantAllowed: true},

		{name: "tools.update_issue выключен", cfg: allowedConfig, method: http.MethodPut, url: updateIssueURL},
		{name: "tools.update_issue включён, update_fields нет ни у одного проекта", cfg: withUpdateIssueWithoutUpdateFields(), method: http.MethodPut, url: updateIssueURL},
		{name: "задача проекта из конфига без update_fields", cfg: withUpdateIssue(), method: http.MethodPut, url: issueURL + "/OTHER-1"},
		{name: "задача проекта не из конфига", cfg: withUpdateIssue(), method: http.MethodPut, url: issueURL + "/SECRET-1"},
		{name: "ключ строчными", cfg: withUpdateIssue(), method: http.MethodPut, url: issueURL + "/proj-7790"},
		{name: "ключ с нулевым номером", cfg: withUpdateIssue(), method: http.MethodPut, url: issueURL + "/PROJ-0"},
		{name: "числовой ID задачи", cfg: withUpdateIssue(), method: http.MethodPut, url: issueURL + "/10001"},
		{name: "пустой ключ", cfg: withUpdateIssue(), method: http.MethodPut, url: issueURL + "/"},
		{name: "путь без ключа", cfg: withUpdateIssue(), method: http.MethodPut, url: issueURL},
		{name: "лишний сегмент перед ключом", cfg: withUpdateIssue(), method: http.MethodPut, url: issueURL + "/SECRET-1/PROJ-7790"},
		{name: "путь с завершающим слэшем", cfg: withUpdateIssue(), method: http.MethodPut, url: updateIssueURL + "/"},
		{name: "путь комментариев", cfg: withAllTools(), method: http.MethodPut, url: updateIssueURL + "/comment"},
		{name: "путь вложений", cfg: withAllTools(), method: http.MethodPut, url: updateIssueURL + "/attachments"},
		{name: "путь исполнителя", cfg: withUpdateIssue(), method: http.MethodPut, url: updateIssueURL + "/assignee"},
		{name: "путь переходов", cfg: withUpdateIssue(), method: http.MethodPut, url: updateIssueURL + "/transitions"},
		{name: "путь в процентной кодировке", cfg: withUpdateIssue(), method: http.MethodPut, url: issueURL + "/PROJ%2D7790"},
		{name: "путь без префикса base_url", cfg: withUpdateIssueAndBasePathJira(), method: http.MethodPut, url: updateIssueURL},
		{name: "метод POST", cfg: withUpdateIssue(), method: http.MethodPost, url: updateIssueURL},
		{name: "метод PATCH", cfg: withUpdateIssue(), method: http.MethodPatch, url: updateIssueURL},
		{name: "метод DELETE", cfg: withUpdateIssue(), method: http.MethodDelete, url: updateIssueURL},
		{name: "метод GET", cfg: withUpdateIssue(), method: http.MethodGet, url: updateIssueURL},
		{name: "другой хост", cfg: withUpdateIssue(), method: http.MethodPut, url: "https://evil.example.com/rest/api/2/issue/PROJ-7790"},
		{name: "заголовок Host другого хоста", cfg: withUpdateIssue(), method: http.MethodPut, url: updateIssueURL, host: "evil.example.com"},
		{name: "схема http", cfg: withUpdateIssue(), method: http.MethodPut, url: "http://jira.example.com/rest/api/2/issue/PROJ-7790"},
		{name: "непустой query", cfg: withUpdateIssue(), method: http.MethodPut, url: updateIssueURL + "?notifyUsers=false"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nextTransport := mocks.NewMockRoundTripper(gomock.NewController(t))
			if tt.wantAllowed {
				expectForwarded(t, nextTransport, tt.url, epicLinkBody)
			}
			guardTransport, err := guard.New(tt.cfg, nextTransport)
			require.NoError(t, err)
			request := jsonRequest(t, tt.method, tt.url, epicLinkBody)
			if tt.host != "" {
				request.Host = tt.host
			}

			response, err := guardTransport.RoundTrip(request)

			requireOutcome(t, tt.wantAllowed, response, err)
		})
	}
}

func TestRoundTripUpdateIssueBody(t *testing.T) {
	oversized := `{"fields":{"customfield_10201":"` + strings.Repeat("x", guard.MaxBodyBytes) + `"}}`
	tests := []struct {
		name        string
		withSummary bool
		url         string
		body        string
		wantAllowed bool
	}{
		{name: "epic link ключом задачи", body: epicLinkBody, wantAllowed: true},
		{name: "epic link null очищает поле", body: clearEpicLinkBody, wantAllowed: true},
		{name: "значение не проверяется", body: `{"fields":{"customfield_10201":{"any":["thing"]}}}`, wantAllowed: true},
		{name: "пробелы между токенами JSON", body: `{ "fields" : { "customfield_10201" : "PROJ-7630" } }`, wantAllowed: true},
		{name: "summary при summary в update_fields", withSummary: true, body: `{"fields":{"summary":"Новое название"}}`, wantAllowed: true},
		{name: "summary рядом с epic_link при summary в update_fields", withSummary: true, body: `{"fields":{"summary":"Новое название","customfield_10201":"PROJ-7630"}}`, wantAllowed: true},

		{name: "без тела", body: ""},
		{name: "невалидный JSON", body: `{"fields":`},
		{name: "тело — массив", body: "[" + epicLinkBody + "]"},
		{name: "мусор после JSON", body: epicLinkBody + `{"update":{}}`},
		{name: "превышение размера", body: oversized},
		{name: "пустой объект", body: `{}`},
		{name: "пустой объект fields", body: `{"fields":{}}`},
		{name: "fields null", body: `{"fields":null}`},
		{name: "fields массивом", body: `{"fields":[]}`},
		{name: "update вместо fields", body: `{"update":{"customfield_10201":[{"set":"PROJ-7630"}]}}`},
		{name: "update рядом с fields", body: `{"fields":{"customfield_10201":"PROJ-7630"},"update":{"labels":[{"add":"x"}]}}`},
		{name: "fields повторяется", body: `{"fields":{"priority":{"name":"High"}},"fields":{"customfield_10201":"PROJ-7630"}}`},
		{name: "поле повторяется", body: `{"fields":{"customfield_10201":"PROJ-7630","customfield_10201":"PROJ-7631"}}`},
		{name: "поле типа задачи вне update_fields", body: `{"fields":{"priority":{"name":"High"}}}`},
		{name: "разрешённое поле рядом с неразрешённым", body: `{"fields":{"customfield_10201":"PROJ-7630","customfield_10203":"x"}}`},
		{name: "summary", body: `{"fields":{"summary":"s"}}`},
		{name: "summary запрещён у другого проекта без summary в update_fields", withSummary: true, url: issueURL + "/OTHER-1", body: `{"fields":{"summary":"s"}}`},
		{name: "пустое имя поля запрещено при summary в update_fields", withSummary: true, body: `{"fields":{"":"x"}}`},
		{name: "assignee", body: `{"fields":{"assignee":{"name":"someone.else"}}}`},
		{name: "project", body: `{"fields":{"project":{"key":"SECRET"}}}`},
		{name: "issuetype", body: `{"fields":{"issuetype":{"id":"10000"}}}`},
		{name: "ключ конфига вместо Jira id", body: `{"fields":{"epic_link":"PROJ-7630"}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nextTransport := mocks.NewMockRoundTripper(gomock.NewController(t))
			targetURL := tt.url
			if targetURL == "" {
				targetURL = updateIssueURL
			}
			if tt.wantAllowed {
				expectForwarded(t, nextTransport, targetURL, tt.body)
			}
			cfg := withUpdateIssue()
			if tt.withSummary {
				cfg = withUpdateIssueWithSummary()
			}
			guardTransport, err := guard.New(cfg, nextTransport)
			require.NoError(t, err)

			response, err := guardTransport.RoundTrip(jsonRequest(t, http.MethodPut, targetURL, tt.body))

			requireOutcome(t, tt.wantAllowed, response, err)
		})
	}
}

const (
	issueAssigneeURL    = issueURL + "/PROJ-7790?fields=assignee"
	issueTransitionsURL = issueURL + "/PROJ-7790/transitions"
	ownAssigneeBody     = `{"id":"10001","key":"PROJ-7790","fields":{"assignee":{"name":"token.owner"}}}`
	transitionsListBody = `{"transitions":[{"id":"11","name":"Start Progress","to":{"name":"In Progress"}},{"id":"21","name":"Review","to":{"name":"In Review"}}]}`
	validTransitionBody = `{"transition":{"id":"11"}}`
)

func withTransitionIssue() config.Config {
	cfg := allowedConfig
	cfg.Tools.TransitionIssue = true
	cfg.Projects = slices.Clone(cfg.Projects)
	cfg.Projects[0].AllowTransitions = true
	return cfg
}

func withOnlyTransitionIssueEnabled() config.Config {
	cfg := withoutAssignToSelf()
	cfg.Tools.CreateIssue = false
	cfg.Tools.TransitionIssue = true
	cfg.Projects[0].AllowTransitions = true
	return cfg
}

func withTransitionIssueWithoutProjects() config.Config {
	cfg := withoutAssignToSelf()
	cfg.Tools.CreateIssue = false
	cfg.Tools.TransitionIssue = true
	return cfg
}

func withTransitionIssueAndBasePathJira() config.Config {
	cfg := withTransitionIssue()
	cfg.BaseURL = withBasePathJira().BaseURL
	return cfg
}

func TestRoundTripIssueAssigneeLookupTarget(t *testing.T) {
	tests := []struct {
		name        string
		cfg         config.Config
		method      string
		url         string
		host        string
		body        io.Reader
		wantAllowed bool
	}{
		{name: "GET assignee задачи проекта с allow_transitions", cfg: withTransitionIssue(), method: http.MethodGet, url: issueAssigneeURL, wantAllowed: true},
		{name: "base_url с путём", cfg: withTransitionIssueAndBasePathJira(), method: http.MethodGet, url: "https://jira.example.com/jira/rest/api/2/issue/PROJ-7790?fields=assignee", wantAllowed: true},
		{name: "заголовок Host совпадает с base_url", cfg: withTransitionIssue(), method: http.MethodGet, url: issueAssigneeURL, host: "jira.example.com", wantAllowed: true},
		{name: "включён только transition_issue", cfg: withOnlyTransitionIssueEnabled(), method: http.MethodGet, url: issueAssigneeURL, wantAllowed: true},
		{name: "GET с http.NoBody", cfg: withTransitionIssue(), method: http.MethodGet, url: issueAssigneeURL, body: http.NoBody, wantAllowed: true},

		{name: "tools.transition_issue выключен", cfg: allowedConfig, method: http.MethodGet, url: issueAssigneeURL},
		{name: "проект без allow_transitions", cfg: withTransitionIssue(), method: http.MethodGet, url: issueURL + "/OTHER-1?fields=assignee"},
		{name: "проект не из конфига", cfg: withTransitionIssue(), method: http.MethodGet, url: issueURL + "/SECRET-1?fields=assignee"},
		{name: "GET задачи без query запрещён", cfg: withTransitionIssue(), method: http.MethodGet, url: issueURL + "/PROJ-7790"},
		{name: "GET задачи с пустым query ?", cfg: withTransitionIssue(), method: http.MethodGet, url: issueURL + "/PROJ-7790?"},
		{name: "GET задачи с другим полем в query", cfg: withTransitionIssue(), method: http.MethodGet, url: issueURL + "/PROJ-7790?fields=summary"},
		{name: "GET задачи с дополнительным полем в query", cfg: withTransitionIssue(), method: http.MethodGet, url: issueURL + "/PROJ-7790?fields=assignee,description"},
		{name: "GET задачи с дополнительным параметром query", cfg: withTransitionIssue(), method: http.MethodGet, url: issueAssigneeURL + "&expand=changelog"},
		{name: "GET с телом", cfg: withTransitionIssue(), method: http.MethodGet, url: issueAssigneeURL, body: strings.NewReader(`{}`)},
		{name: "PUT с query fields=assignee запрещён", cfg: withAllTools(), method: http.MethodPut, url: issueAssigneeURL, body: strings.NewReader(epicLinkBody)},
		{name: "DELETE задачи с query запрещён", cfg: withTransitionIssue(), method: http.MethodDelete, url: issueAssigneeURL},
		{name: "числовой ID задачи", cfg: withTransitionIssue(), method: http.MethodGet, url: issueURL + "/10001?fields=assignee"},
		{name: "ключ строчными", cfg: withTransitionIssue(), method: http.MethodGet, url: issueURL + "/proj-1?fields=assignee"},
		{name: "путь в процентной кодировке", cfg: withTransitionIssue(), method: http.MethodGet, url: issueURL + "/PROJ%2D7790?fields=assignee"},
		{name: "путь без префикса base_url", cfg: withTransitionIssueAndBasePathJira(), method: http.MethodGet, url: issueAssigneeURL},
		{name: "другой хост", cfg: withTransitionIssue(), method: http.MethodGet, url: "https://evil.example.com/rest/api/2/issue/PROJ-7790?fields=assignee"},
		{name: "заголовок Host другого хоста", cfg: withTransitionIssue(), method: http.MethodGet, url: issueAssigneeURL, host: "evil.example.com"},
		{name: "схема http", cfg: withTransitionIssue(), method: http.MethodGet, url: "http://jira.example.com/rest/api/2/issue/PROJ-7790?fields=assignee"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			nextTransport := mocks.NewMockRoundTripper(ctrl)
			if tt.wantAllowed {
				expectForwardedGet(t, nextTransport, tt.url, http.StatusOK, lookupResponseBody(ctrl, ownAssigneeBody, nil))
			}
			guardTransport, err := guard.New(tt.cfg, nextTransport)
			require.NoError(t, err)
			request, err := http.NewRequestWithContext(t.Context(), tt.method, tt.url, tt.body)
			require.NoError(t, err)
			if tt.host != "" {
				request.Host = tt.host
			}

			response, err := guardTransport.RoundTrip(request)

			if !tt.wantAllowed {
				requireForbidden(t, response, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, response.StatusCode)
			require.JSONEq(t, ownAssigneeBody, readAll(t, response.Body))
			require.NoError(t, response.Body.Close())
		})
	}
}

func TestRoundTripTransitionsLookupTarget(t *testing.T) {
	tests := []struct {
		name        string
		cfg         config.Config
		method      string
		url         string
		host        string
		body        io.Reader
		wantAllowed bool
	}{
		{name: "GET transitions задачи проекта с allow_transitions", cfg: withTransitionIssue(), method: http.MethodGet, url: issueTransitionsURL, wantAllowed: true},
		{name: "base_url с путём", cfg: withTransitionIssueAndBasePathJira(), method: http.MethodGet, url: "https://jira.example.com/jira/rest/api/2/issue/PROJ-7790/transitions", wantAllowed: true},
		{name: "заголовок Host совпадает с base_url", cfg: withTransitionIssue(), method: http.MethodGet, url: issueTransitionsURL, host: "jira.example.com", wantAllowed: true},
		{name: "включён только transition_issue", cfg: withOnlyTransitionIssueEnabled(), method: http.MethodGet, url: issueTransitionsURL, wantAllowed: true},
		{name: "GET с http.NoBody", cfg: withTransitionIssue(), method: http.MethodGet, url: issueTransitionsURL, body: http.NoBody, wantAllowed: true},

		{name: "tools.transition_issue выключен", cfg: allowedConfig, method: http.MethodGet, url: issueTransitionsURL},
		{name: "проект без allow_transitions", cfg: withTransitionIssue(), method: http.MethodGet, url: issueURL + "/OTHER-1/transitions"},
		{name: "проект не из конфига", cfg: withTransitionIssue(), method: http.MethodGet, url: issueURL + "/SECRET-1/transitions"},
		{name: "GET с телом", cfg: withTransitionIssue(), method: http.MethodGet, url: issueTransitionsURL, body: strings.NewReader(`{}`)},
		{name: "GET с query запрещён", cfg: withTransitionIssue(), method: http.MethodGet, url: issueTransitionsURL + "?expand=transitions.fields"},
		{name: "GET с query fields=assignee запрещён", cfg: withTransitionIssue(), method: http.MethodGet, url: issueTransitionsURL + "?fields=assignee"},
		{name: "подресурс после transitions", cfg: withTransitionIssue(), method: http.MethodGet, url: issueTransitionsURL + "/11"},
		{name: "завершающий слэш", cfg: withTransitionIssue(), method: http.MethodGet, url: issueTransitionsURL + "/"},
		{name: "метод PUT transitions", cfg: withTransitionIssue(), method: http.MethodPut, url: issueTransitionsURL},
		{name: "метод DELETE transitions", cfg: withTransitionIssue(), method: http.MethodDelete, url: issueTransitionsURL},
		{name: "путь в процентной кодировке", cfg: withTransitionIssue(), method: http.MethodGet, url: issueURL + "/PROJ-7790/%74ransitions"},
		{name: "путь без префикса base_url", cfg: withTransitionIssueAndBasePathJira(), method: http.MethodGet, url: issueTransitionsURL},
		{name: "другой хост", cfg: withTransitionIssue(), method: http.MethodGet, url: "https://evil.example.com/rest/api/2/issue/PROJ-7790/transitions"},
		{name: "заголовок Host другого хоста", cfg: withTransitionIssue(), method: http.MethodGet, url: issueTransitionsURL, host: "evil.example.com"},
		{name: "схема http", cfg: withTransitionIssue(), method: http.MethodGet, url: "http://jira.example.com/rest/api/2/issue/PROJ-7790/transitions"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			nextTransport := mocks.NewMockRoundTripper(ctrl)
			if tt.wantAllowed {
				expectForwardedGet(t, nextTransport, tt.url, http.StatusOK, lookupResponseBody(ctrl, transitionsListBody, nil))
			}
			guardTransport, err := guard.New(tt.cfg, nextTransport)
			require.NoError(t, err)
			request, err := http.NewRequestWithContext(t.Context(), tt.method, tt.url, tt.body)
			require.NoError(t, err)
			if tt.host != "" {
				request.Host = tt.host
			}

			response, err := guardTransport.RoundTrip(request)

			if !tt.wantAllowed {
				requireForbidden(t, response, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, response.StatusCode)
			require.JSONEq(t, transitionsListBody, readAll(t, response.Body))
			require.NoError(t, response.Body.Close())
		})
	}
}

func TestRoundTripTransitionIssueAfterLookups(t *testing.T) {
	errBodyRead := errors.New("connection reset while reading response")
	oversizedAssigneeResp := `{"id":"10001","fields":{"assignee":{"name":"token.owner","displayName":"` + strings.Repeat("x", guard.MaxBodyBytes) + `"}}}`
	oversizedTransitionsResp := `{"transitions":[{"id":"11","name":"` + strings.Repeat("x", guard.MaxBodyBytes) + `"}]}`
	oversizedPostBody := `{"transition":{"id":"` + strings.Repeat("1", guard.MaxBodyBytes) + `"}}`
	tests := []struct {
		name               string
		cfg                func() config.Config
		skipOwner          bool
		skipAssignee       bool
		assigneeStatus     int
		assigneeResp       string
		assigneeReadErr    error
		wantAssigneeErr    error
		skipTransitions    bool
		transitionsStatus  int
		transitionsResp    string
		transitionsReadErr error
		wantTransitionsErr error
		postURL            string
		postBody           string
		wantAllowed        bool
	}{
		{
			name:           "своя задача и валидный transition id → POST пропускается",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: validTransitionBody,
			wantAllowed: true,
		},
		{
			name:           "base_url с путём → все запросы с префиксом пропускаются",
			cfg:            withTransitionIssueAndBasePathJira,
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: "https://jira.example.com/jira/rest/api/2/issue/PROJ-7790/transitions", postBody: validTransitionBody,
			wantAllowed: true,
		},
		{
			name:           "включён только transition_issue",
			cfg:            withOnlyTransitionIssueEnabled,
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: validTransitionBody,
			wantAllowed: true,
		},

		{
			name:           "POST до запроса владельца токена отклонён",
			skipOwner:      true,
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: validTransitionBody,
		},
		{
			name:              "POST до проверки исполнителя задачи отклонён",
			skipAssignee:      true,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: validTransitionBody,
		},
		{
			name:           "POST до получения списка переходов отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			skipTransitions: true,
			postURL:         issueTransitionsURL, postBody: validTransitionBody,
		},
		{
			name:           "задача назначена на другого пользователя → POST отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: `{"fields":{"assignee":{"name":"someone.else"}}}`,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: validTransitionBody,
		},
		{
			name:           "задача ни на кого не назначена (assignee null) → POST отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: `{"fields":{"assignee":null}}`,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: validTransitionBody,
		},
		{
			name:           "transition id отсутствует в списке переходов задачи → POST отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: `{"transition":{"id":"99"}}`,
		},
		{
			name:           "проверена PROJ-7790, POST на PROJ-7791 отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueURL + "/PROJ-7791/transitions", postBody: validTransitionBody,
		},
		{
			name:           "GET assignee 404 → исполнитель не запомнен, POST отклонён",
			assigneeStatus: http.StatusNotFound, assigneeResp: `{"errorMessages":["Issue Does Not Exist"]}`,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: validTransitionBody,
		},
		{
			name:           "GET assignee 500 → исполнитель не запомнен, POST отклонён",
			assigneeStatus: http.StatusInternalServerError, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: validTransitionBody,
		},
		{
			name:           "GET assignee не JSON → POST отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: `<html>login</html>`,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: validTransitionBody,
		},
		{
			name:           "GET assignee больше 1 MiB → ErrIssueAssigneeResponse, POST отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: oversizedAssigneeResp,
			wantAssigneeErr:   guard.ErrIssueAssigneeResponse,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: validTransitionBody,
		},
		{
			name:           "GET assignee ошибка чтения → ErrIssueAssigneeResponse, POST отклонён",
			assigneeStatus: http.StatusOK, assigneeReadErr: errBodyRead,
			wantAssigneeErr:   guard.ErrIssueAssigneeResponse,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: validTransitionBody,
		},
		{
			name:           "GET transitions 500 → переходы не запомнены, POST отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusInternalServerError, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: validTransitionBody,
		},
		{
			name:           "GET transitions не JSON → POST отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: `<html>login</html>`,
			postURL: issueTransitionsURL, postBody: validTransitionBody,
		},
		{
			name:           "GET transitions больше 1 MiB → ErrTransitionsResponse, POST отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: oversizedTransitionsResp,
			wantTransitionsErr: guard.ErrTransitionsResponse,
			postURL:            issueTransitionsURL, postBody: validTransitionBody,
		},
		{
			name:           "GET transitions ошибка чтения → ErrTransitionsResponse, POST отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsReadErr: errBodyRead,
			wantTransitionsErr: guard.ErrTransitionsResponse,
			postURL:            issueTransitionsURL, postBody: validTransitionBody,
		},
		{
			name:            "tools.transition_issue выключен → POST отклонён",
			cfg:             func() config.Config { return allowedConfig },
			skipAssignee:    true,
			skipTransitions: true,
			postURL:         issueTransitionsURL, postBody: validTransitionBody,
		},
		{
			name:           "POST с fields рядом с transition отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: `{"transition":{"id":"11"},"fields":{"resolution":{"name":"Done"}}}`,
		},
		{
			name:           "POST с update рядом с transition отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: `{"transition":{"id":"11"},"update":{"comment":[{"add":{"body":"x"}}]}}`,
		},
		{
			name:           "POST transition с лишним ключом name отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: `{"transition":{"id":"11","name":"Start Progress"}}`,
		},
		{
			name:           "POST transition id числом отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: `{"transition":{"id":11}}`,
		},
		{
			name:           "POST transition id null отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: `{"transition":{"id":null}}`,
		},
		{
			name:           "POST transition id пустой строкой отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: `{"transition":{"id":""}}`,
		},
		{
			name:           "POST без тела отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: "",
		},
		{
			name:           "POST с телом больше MaxBodyBytes отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: oversizedPostBody,
		},
		{
			name:           "POST с дубликатом id отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: `{"transition":{"id":"99","id":"11"}}`,
		},
		{
			name:           "POST с мусором после JSON отклонён",
			assigneeStatus: http.StatusOK, assigneeResp: ownAssigneeBody,
			transitionsStatus: http.StatusOK, transitionsResp: transitionsListBody,
			postURL: issueTransitionsURL, postBody: validTransitionBody + `{}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			nextTransport := mocks.NewMockRoundTripper(ctrl)
			cfg := withTransitionIssue()
			if tt.cfg != nil {
				cfg = tt.cfg()
			}
			basePrefix := cfg.BaseURL + "/rest/api/2"
			guardTransport, err := guard.New(cfg, nextTransport)
			require.NoError(t, err)

			if !tt.skipOwner {
				mustLookupGet(t, ctrl, nextTransport, guardTransport, basePrefix+"/myself", tokenOwnerBody)
			}

			if !tt.skipAssignee {
				roundTripLookup(t, ctrl, nextTransport, guardTransport, basePrefix+"/issue/PROJ-7790?fields=assignee",
					tt.assigneeStatus, tt.assigneeResp, tt.assigneeReadErr, tt.wantAssigneeErr)
			}

			if !tt.skipTransitions {
				roundTripLookup(t, ctrl, nextTransport, guardTransport, basePrefix+"/issue/PROJ-7790/transitions",
					tt.transitionsStatus, tt.transitionsResp, tt.transitionsReadErr, tt.wantTransitionsErr)
			}

			if tt.wantAllowed {
				expectForwarded(t, nextTransport, tt.postURL, tt.postBody)
			}
			response, err := guardTransport.RoundTrip(jsonRequest(t, http.MethodPost, tt.postURL, tt.postBody))

			requireOutcome(t, tt.wantAllowed, response, err)
		})
	}
}

func mustLookupGet(
	t *testing.T,
	ctrl *gomock.Controller,
	nextTransport *mocks.MockRoundTripper,
	guardTransport *guard.Transport,
	lookupURL, respBody string,
) {
	t.Helper()
	expectForwardedGet(t, nextTransport, lookupURL, http.StatusOK, lookupResponseBody(ctrl, respBody, nil))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, lookupURL, nil)
	require.NoError(t, err)
	resp, err := guardTransport.RoundTrip(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, resp.Body.Close())
}

func roundTripLookup(
	t *testing.T,
	ctrl *gomock.Controller,
	nextTransport *mocks.MockRoundTripper,
	guardTransport *guard.Transport,
	lookupURL string,
	status int,
	respBody string,
	readErr, wantErr error,
) {
	t.Helper()
	expectForwardedGet(t, nextTransport, lookupURL, status, lookupResponseBody(ctrl, respBody, readErr))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, lookupURL, nil)
	require.NoError(t, err)
	resp, err := guardTransport.RoundTrip(req)
	if wantErr != nil {
		require.ErrorIs(t, err, wantErr)
		require.Nil(t, resp)
		return
	}
	require.NoError(t, err)
	require.Equal(t, status, resp.StatusCode)
	require.Equal(t, respBody, readAll(t, resp.Body))
	require.NoError(t, resp.Body.Close())
}

func TestRoundTripTransitionClearsCachedState(t *testing.T) {
	errNetwork := errors.New("connection reset")
	oversizedBody := `{"fields":{"assignee":{"name":"` + strings.Repeat("a", guard.MaxBodyBytes) + `"}}}`

	t.Run("повторный POST без нового GET transitions и GET assignee отклонён", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		nextTransport := mocks.NewMockRoundTripper(ctrl)
		guardTransport, err := guard.New(withTransitionIssue(), nextTransport)
		require.NoError(t, err)

		mustLookupGet(t, ctrl, nextTransport, guardTransport, tokenOwnerURL, tokenOwnerBody)
		mustLookupGet(t, ctrl, nextTransport, guardTransport, issueAssigneeURL, ownAssigneeBody)
		mustLookupGet(t, ctrl, nextTransport, guardTransport, issueTransitionsURL, transitionsListBody)

		expectForwarded(t, nextTransport, issueTransitionsURL, validTransitionBody)
		resp, err := guardTransport.RoundTrip(jsonRequest(t, http.MethodPost, issueTransitionsURL, validTransitionBody))
		requireOutcome(t, true, resp, err)

		resp, err = guardTransport.RoundTrip(jsonRequest(t, http.MethodPost, issueTransitionsURL, validTransitionBody))
		requireOutcome(t, false, resp, err)
	})

	t.Run("после POST сбрасывается и кэш assignee — новый GET transitions без GET assignee не даёт сделать POST", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		nextTransport := mocks.NewMockRoundTripper(ctrl)
		guardTransport, err := guard.New(withTransitionIssue(), nextTransport)
		require.NoError(t, err)

		mustLookupGet(t, ctrl, nextTransport, guardTransport, tokenOwnerURL, tokenOwnerBody)
		mustLookupGet(t, ctrl, nextTransport, guardTransport, issueAssigneeURL, ownAssigneeBody)
		mustLookupGet(t, ctrl, nextTransport, guardTransport, issueTransitionsURL, transitionsListBody)

		expectForwarded(t, nextTransport, issueTransitionsURL, validTransitionBody)
		resp, err := guardTransport.RoundTrip(jsonRequest(t, http.MethodPost, issueTransitionsURL, validTransitionBody))
		requireOutcome(t, true, resp, err)

		mustLookupGet(t, ctrl, nextTransport, guardTransport, issueTransitionsURL, transitionsListBody)

		resp, err = guardTransport.RoundTrip(jsonRequest(t, http.MethodPost, issueTransitionsURL, validTransitionBody))
		requireOutcome(t, false, resp, err)
	})

	t.Run("обновление assignee на null сбрасывает прежнего исполнителя", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		nextTransport := mocks.NewMockRoundTripper(ctrl)
		guardTransport, err := guard.New(withTransitionIssue(), nextTransport)
		require.NoError(t, err)

		mustLookupGet(t, ctrl, nextTransport, guardTransport, tokenOwnerURL, tokenOwnerBody)
		mustLookupGet(t, ctrl, nextTransport, guardTransport, issueAssigneeURL, ownAssigneeBody)
		mustLookupGet(t, ctrl, nextTransport, guardTransport, issueAssigneeURL, `{"fields":{"assignee":null}}`)
		mustLookupGet(t, ctrl, nextTransport, guardTransport, issueTransitionsURL, transitionsListBody)

		resp, err := guardTransport.RoundTrip(jsonRequest(t, http.MethodPost, issueTransitionsURL, validTransitionBody))
		requireOutcome(t, false, resp, err)
	})

	failureCases := []struct {
		name      string
		targetURL string
		setup     func(t *testing.T, ctrl *gomock.Controller, nextTransport *mocks.MockRoundTripper)
		wantErr   error
	}{
		{
			name:      "GET assignee 500 сбрасывает прежнего исполнителя",
			targetURL: issueAssigneeURL,
			setup: func(t *testing.T, ctrl *gomock.Controller, nextTransport *mocks.MockRoundTripper) {
				expectForwardedGet(t, nextTransport, issueAssigneeURL, http.StatusInternalServerError, lookupResponseBody(ctrl, `{}`, nil))
			},
		},
		{
			name:      "GET assignee сетевая ошибка сбрасывает прежнего исполнителя",
			targetURL: issueAssigneeURL,
			setup: func(_ *testing.T, _ *gomock.Controller, nextTransport *mocks.MockRoundTripper) {
				nextTransport.EXPECT().RoundTrip(gomock.Any()).Return(nil, errNetwork)
			},
			wantErr: errNetwork,
		},
		{
			name:      "GET assignee больше 1 MiB сбрасывает прежнего исполнителя",
			targetURL: issueAssigneeURL,
			setup: func(t *testing.T, ctrl *gomock.Controller, nextTransport *mocks.MockRoundTripper) {
				expectForwardedGet(t, nextTransport, issueAssigneeURL, http.StatusOK, lookupResponseBody(ctrl, oversizedBody, nil))
			},
			wantErr: guard.ErrIssueAssigneeResponse,
		},
		{
			name:      "GET transitions 500 сбрасывает прежние переходы",
			targetURL: issueTransitionsURL,
			setup: func(t *testing.T, ctrl *gomock.Controller, nextTransport *mocks.MockRoundTripper) {
				expectForwardedGet(t, nextTransport, issueTransitionsURL, http.StatusInternalServerError, lookupResponseBody(ctrl, `{}`, nil))
			},
		},
		{
			name:      "GET transitions сетевая ошибка сбрасывает прежние переходы",
			targetURL: issueTransitionsURL,
			setup: func(_ *testing.T, _ *gomock.Controller, nextTransport *mocks.MockRoundTripper) {
				nextTransport.EXPECT().RoundTrip(gomock.Any()).Return(nil, errNetwork)
			},
			wantErr: errNetwork,
		},
		{
			name:      "GET transitions больше 1 MiB сбрасывает прежние переходы",
			targetURL: issueTransitionsURL,
			setup: func(t *testing.T, ctrl *gomock.Controller, nextTransport *mocks.MockRoundTripper) {
				expectForwardedGet(t, nextTransport, issueTransitionsURL, http.StatusOK, lookupResponseBody(ctrl, oversizedBody, nil))
			},
			wantErr: guard.ErrTransitionsResponse,
		},
	}
	for _, tc := range failureCases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			nextTransport := mocks.NewMockRoundTripper(ctrl)
			guardTransport, err := guard.New(withTransitionIssue(), nextTransport)
			require.NoError(t, err)

			mustLookupGet(t, ctrl, nextTransport, guardTransport, tokenOwnerURL, tokenOwnerBody)
			mustLookupGet(t, ctrl, nextTransport, guardTransport, issueAssigneeURL, ownAssigneeBody)
			mustLookupGet(t, ctrl, nextTransport, guardTransport, issueTransitionsURL, transitionsListBody)

			tc.setup(t, ctrl, nextTransport)
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tc.targetURL, nil)
			require.NoError(t, err)
			resp, err := guardTransport.RoundTrip(req)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				require.Nil(t, resp)
			} else {
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
			}

			resp, err = guardTransport.RoundTrip(jsonRequest(t, http.MethodPost, issueTransitionsURL, validTransitionBody))
			requireOutcome(t, false, resp, err)
		})
	}
}

func TestRoundTripTarget(t *testing.T) {
	tests := []struct {
		name        string
		cfg         config.Config
		method      string
		url         string
		host        string
		wantAllowed bool
	}{
		{name: "POST на создание задачи", cfg: allowedConfig, method: http.MethodPost, url: issueURL, wantAllowed: true},
		{name: "base_url с путём", cfg: withBasePathJira(), method: http.MethodPost, url: "https://jira.example.com/jira/rest/api/2/issue", wantAllowed: true},
		{name: "заголовок Host совпадает с base_url", cfg: allowedConfig, method: http.MethodPost, url: issueURL, host: "jira.example.com", wantAllowed: true},

		{name: "tools.create_issue выключен", cfg: withCreateIssueDisabled(), method: http.MethodPost, url: issueURL},
		{name: "метод PUT", cfg: allowedConfig, method: http.MethodPut, url: issueURL},
		{name: "метод GET", cfg: allowedConfig, method: http.MethodGet, url: issueURL},
		{name: "другой хост", cfg: allowedConfig, method: http.MethodPost, url: "https://evil.example.com/rest/api/2/issue"},
		{name: "заголовок Host другого хоста", cfg: allowedConfig, method: http.MethodPost, url: issueURL, host: "evil.example.com"},
		{name: "схема http", cfg: allowedConfig, method: http.MethodPost, url: "http://jira.example.com/rest/api/2/issue"},
		{name: "путь конкретной задачи", cfg: allowedConfig, method: http.MethodPost, url: issueURL + "/PROJ-1"},
		{name: "тело создания задачи на путь комментариев", cfg: withAddComment(), method: http.MethodPost, url: commentAPIURL},
		{name: "тело создания задачи на путь связей", cfg: withLinkIssues(), method: http.MethodPost, url: issueLinkURL},
		{name: "путь с завершающим слэшем", cfg: allowedConfig, method: http.MethodPost, url: issueURL + "/"},
		{name: "путь search", cfg: allowedConfig, method: http.MethodPost, url: "https://jira.example.com/rest/api/2/search"},
		{name: "путь без префикса base_url", cfg: withBasePathJira(), method: http.MethodPost, url: issueURL},
		{name: "непустой query", cfg: allowedConfig, method: http.MethodPost, url: issueURL + "?updateHistory=true"},
		{name: "пустой query со знаком вопроса", cfg: allowedConfig, method: http.MethodPost, url: issueURL + "?"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nextTransport := mocks.NewMockRoundTripper(gomock.NewController(t))
			if tt.wantAllowed {
				expectForwarded(t, nextTransport, tt.url, epicBody)
			}
			guardTransport, err := guard.New(tt.cfg, nextTransport)
			require.NoError(t, err)
			request, err := http.NewRequestWithContext(t.Context(), tt.method, tt.url, strings.NewReader(epicBody))
			require.NoError(t, err)
			if tt.host != "" {
				request.Host = tt.host
			}

			response, err := guardTransport.RoundTrip(request)

			requireOutcome(t, tt.wantAllowed, response, err)
		})
	}
}

func TestRoundTripBody(t *testing.T) {
	oversized := `{"fields":{"project":{"key":"PROJ"},"issuetype":{"id":"10000"},"summary":"` + strings.Repeat("x", guard.MaxBodyBytes) + `"}}`
	tests := []struct {
		name        string
		body        string
		wantAllowed bool
	}{
		{name: "Epic со всеми разрешёнными полями", body: epicBody, wantAllowed: true},
		{name: "Story только с summary", body: `{"fields":{"project":{"key":"PROJ"},"issuetype":{"id":"11203"},"summary":"s"}}`, wantAllowed: true},
		{name: "тип без дополнительных полей принимает summary", body: `{"fields":{"project":{"key":"OTHER"},"issuetype":{"id":"3"},"summary":"s"}}`, wantAllowed: true},

		{name: "без тела", body: ""},
		{name: "невалидный JSON", body: `{"fields":`},
		{name: "тело — массив", body: `[{"fields":{}}]`},
		{name: "мусор после JSON", body: epicBody + `{"update":{}}`},
		{name: "превышение размера", body: oversized},
		{name: "update рядом с fields", body: `{"fields":{"project":{"key":"PROJ"},"issuetype":{"id":"10000"},"summary":"s"},"update":{"labels":[{"add":"x"}]}}`},
		{name: "без fields", body: `{"update":{}}`},
		{name: "fields не объект", body: `{"fields":[]}`},
		{name: "fields null", body: `{"fields":null}`},
		{name: "fields повторяется", body: `{"fields":{"project":{"key":"SECRET"},"issuetype":{"id":"10000"},"summary":"s"},"fields":{"project":{"key":"PROJ"},"issuetype":{"id":"10000"},"summary":"s"}}`},
		{name: "без project", body: `{"fields":{"issuetype":{"id":"10000"},"summary":"s"}}`},
		{name: "чужой проект", body: `{"fields":{"project":{"key":"SECRET"},"issuetype":{"id":"10000"},"summary":"s"}}`},
		{name: "проект без типов", body: `{"fields":{"project":{"key":"SUPPORT"},"issuetype":{"id":"3"},"summary":"s"}}`},
		{name: "project повторяется", body: `{"fields":{"project":{"key":"SECRET"},"project":{"key":"PROJ"},"issuetype":{"id":"10000"},"summary":"s"}}`},
		{name: "project с лишним ключом", body: `{"fields":{"project":{"key":"PROJ","id":"1"},"issuetype":{"id":"10000"},"summary":"s"}}`},
		{name: "key в project повторяется", body: `{"fields":{"project":{"key":"SECRET","key":"PROJ"},"issuetype":{"id":"10000"},"summary":"s"}}`},
		{name: "project по id", body: `{"fields":{"project":{"id":"1"},"issuetype":{"id":"10000"},"summary":"s"}}`},
		{name: "project строкой", body: `{"fields":{"project":"PROJ","issuetype":{"id":"10000"},"summary":"s"}}`},
		{name: "без issuetype", body: `{"fields":{"project":{"key":"PROJ"},"summary":"s"}}`},
		{name: "issuetype OTHER в проекте PROJ", body: `{"fields":{"project":{"key":"PROJ"},"issuetype":{"id":"3"},"summary":"s"}}`},
		{name: "issuetype по name", body: `{"fields":{"project":{"key":"PROJ"},"issuetype":{"name":"Epic"},"summary":"s"}}`},
		{name: "issuetype id числом", body: `{"fields":{"project":{"key":"PROJ"},"issuetype":{"id":10000},"summary":"s"}}`},
		{name: "id в issuetype повторяется", body: `{"fields":{"project":{"key":"PROJ"},"issuetype":{"id":"3","id":"10000"},"summary":"s"}}`},
		{name: "поле, не разрешённое типу", body: `{"fields":{"project":{"key":"PROJ"},"issuetype":{"id":"10000"},"summary":"s","customfield_10201":"PROJ-1"}}`},
		{name: "поле по ключу конфига вместо ID Jira", body: `{"fields":{"project":{"key":"PROJ"},"issuetype":{"id":"10000"},"summary":"s","epic_name":"x"}}`},
		{name: "issuelinks не входит в разрешённые поля", body: `{"fields":{"project":{"key":"PROJ"},"issuetype":{"id":"10000"},"summary":"s","issuelinks":[]}}`},
		{name: "описание у типа без полей", body: `{"fields":{"project":{"key":"OTHER"},"issuetype":{"id":"3"},"summary":"s","description":"d"}}`},
		{name: "assignee до запроса владельца токена", body: `{"fields":{"project":{"key":"PROJ"},"issuetype":{"id":"10000"},"summary":"s","assignee":{"name":"token.owner"}}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nextTransport := mocks.NewMockRoundTripper(gomock.NewController(t))
			if tt.wantAllowed {
				expectForwarded(t, nextTransport, issueURL, tt.body)
			}
			guardTransport, err := guard.New(allowedConfig, nextTransport)
			require.NoError(t, err)
			var body io.Reader
			if tt.body != "" {
				body = strings.NewReader(tt.body)
			}
			request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, issueURL, body)
			require.NoError(t, err)

			response, err := guardTransport.RoundTrip(request)

			requireOutcome(t, tt.wantAllowed, response, err)
		})
	}
}

func TestRoundTripTokenOwnerLookupTarget(t *testing.T) {
	tests := []struct {
		name        string
		cfg         config.Config
		method      string
		url         string
		host        string
		body        io.Reader
		wantAllowed bool
	}{
		{name: "GET владельца токена", cfg: allowedConfig, method: http.MethodGet, url: tokenOwnerURL, wantAllowed: true},
		{name: "GET владельца токена с http.NoBody", cfg: allowedConfig, method: http.MethodGet, url: tokenOwnerURL, body: http.NoBody, wantAllowed: true},
		{name: "base_url с путём", cfg: withBasePathJira(), method: http.MethodGet, url: "https://jira.example.com/jira/rest/api/2/myself", wantAllowed: true},
		{name: "заголовок Host совпадает с base_url", cfg: allowedConfig, method: http.MethodGet, url: tokenOwnerURL, host: "jira.example.com", wantAllowed: true},
		{name: "GET владельца токена при включённом только update_comment", cfg: withOnlyUpdateCommentEnabled(), method: http.MethodGet, url: tokenOwnerURL, wantAllowed: true},
		{name: "GET владельца токена при включённом только transition_issue", cfg: withOnlyTransitionIssueEnabled(), method: http.MethodGet, url: tokenOwnerURL, wantAllowed: true},

		{name: "ни у одного проекта нет assign_to_self", cfg: withoutAssignToSelf(), method: http.MethodGet, url: tokenOwnerURL},
		{name: "assign_to_self есть, tools.create_issue выключен", cfg: withCreateIssueDisabled(), method: http.MethodGet, url: tokenOwnerURL},
		{name: "tools.transition_issue включён, но нет проектов с allow_transitions", cfg: withTransitionIssueWithoutProjects(), method: http.MethodGet, url: tokenOwnerURL},
		{name: "GET с телом", cfg: allowedConfig, method: http.MethodGet, url: tokenOwnerURL, body: strings.NewReader(`{}`)},
		{name: "метод POST", cfg: allowedConfig, method: http.MethodPost, url: tokenOwnerURL},
		{name: "метод HEAD", cfg: allowedConfig, method: http.MethodHead, url: tokenOwnerURL},
		{name: "другой хост", cfg: allowedConfig, method: http.MethodGet, url: "https://evil.example.com/rest/api/2/myself"},
		{name: "заголовок Host другого хоста", cfg: allowedConfig, method: http.MethodGet, url: tokenOwnerURL, host: "evil.example.com"},
		{name: "схема http", cfg: allowedConfig, method: http.MethodGet, url: "http://jira.example.com/rest/api/2/myself"},
		{name: "путь с завершающим слэшем", cfg: allowedConfig, method: http.MethodGet, url: tokenOwnerURL + "/"},
		{name: "путь в процентной кодировке", cfg: allowedConfig, method: http.MethodGet, url: "https://jira.example.com/rest/api/2/my%73elf"},
		{name: "путь без префикса base_url", cfg: withBasePathJira(), method: http.MethodGet, url: tokenOwnerURL},
		{name: "путь user", cfg: allowedConfig, method: http.MethodGet, url: "https://jira.example.com/rest/api/2/user"},
		{name: "непустой query", cfg: allowedConfig, method: http.MethodGet, url: tokenOwnerURL + "?expand=groups"},
		{name: "пустой query со знаком вопроса", cfg: allowedConfig, method: http.MethodGet, url: tokenOwnerURL + "?"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			nextTransport := mocks.NewMockRoundTripper(ctrl)
			if tt.wantAllowed {
				expectForwardedGet(t, nextTransport, tt.url, http.StatusOK, lookupResponseBody(ctrl, tokenOwnerBody, nil))
			}
			guardTransport, err := guard.New(tt.cfg, nextTransport)
			require.NoError(t, err)
			request, err := http.NewRequestWithContext(t.Context(), tt.method, tt.url, tt.body)
			require.NoError(t, err)
			if tt.host != "" {
				request.Host = tt.host
			}

			response, err := guardTransport.RoundTrip(request)

			if !tt.wantAllowed {
				requireForbidden(t, response, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, response.StatusCode)
			require.NoError(t, response.Body.Close())
		})
	}
}

func epicWithAssignee(assigneeJSON string) string {
	return `{"fields":{"project":{"key":"PROJ"},"issuetype":{"id":"10000"},"summary":"s","assignee":` + assigneeJSON + `}}`
}

func TestRoundTripAssigneeAfterTokenOwnerLookup(t *testing.T) {
	errBodyRead := errors.New("connection reset while reading body")
	oversizedTokenOwnerBody := `{"name":"token.owner","displayName":"` + strings.Repeat("x", guard.MaxBodyBytes) + `"}`
	tests := []struct {
		name          string
		lookupStatus  int
		lookupBody    string
		lookupReadErr error
		wantLookupErr error
		createBody    string
		wantAllowed   bool
	}{
		{
			name:         "assignee — запомненный владелец токена",
			lookupStatus: http.StatusOK, lookupBody: tokenOwnerBody,
			createBody:  epicWithAssignee(`{"name":"token.owner"}`),
			wantAllowed: true,
		},
		{
			name:         "без assignee после запроса владельца",
			lookupStatus: http.StatusOK, lookupBody: tokenOwnerBody,
			createBody:  `{"fields":{"project":{"key":"PROJ"},"issuetype":{"id":"11203"},"summary":"s"}}`,
			wantAllowed: true,
		},

		{
			name:         "assignee — другой пользователь",
			lookupStatus: http.StatusOK, lookupBody: tokenOwnerBody,
			createBody: epicWithAssignee(`{"name":"someone.else"}`),
		},
		{
			name:         "ответ 500 — владелец не запомнен, assignee отклонён",
			lookupStatus: http.StatusInternalServerError, lookupBody: tokenOwnerBody,
			createBody: epicWithAssignee(`{"name":"token.owner"}`),
		},
		{
			name:         "ответ без name — пустой assignee отклонён",
			lookupStatus: http.StatusOK, lookupBody: `{"displayName":"Token Owner"}`,
			createBody: epicWithAssignee(`{"name":""}`),
		},
		{
			name:         "ответ не JSON — владелец не запомнен, assignee отклонён",
			lookupStatus: http.StatusOK, lookupBody: `<html>login</html>`,
			createBody: epicWithAssignee(`{"name":"token.owner"}`),
		},
		{
			name:         "ответ больше 1 MiB — ErrTokenOwnerResponse, assignee отклонён",
			lookupStatus: http.StatusOK, lookupBody: oversizedTokenOwnerBody,
			wantLookupErr: guard.ErrTokenOwnerResponse,
			createBody:    epicWithAssignee(`{"name":"token.owner"}`),
		},
		{
			name:         "ответ не читается — ErrTokenOwnerResponse, assignee отклонён",
			lookupStatus: http.StatusOK, lookupReadErr: errBodyRead,
			wantLookupErr: guard.ErrTokenOwnerResponse,
			createBody:    epicWithAssignee(`{"name":"token.owner"}`),
		},
		{
			name:         "assignee у проекта без assign_to_self",
			lookupStatus: http.StatusOK, lookupBody: tokenOwnerBody,
			createBody: `{"fields":{"project":{"key":"OTHER"},"issuetype":{"id":"3"},"summary":"s","assignee":{"name":"token.owner"}}}`,
		},
		{
			name:         "assignee с лишним ключом",
			lookupStatus: http.StatusOK, lookupBody: tokenOwnerBody,
			createBody: epicWithAssignee(`{"name":"token.owner","key":"x"}`),
		},
		{
			name:         "name в assignee повторяется",
			lookupStatus: http.StatusOK, lookupBody: tokenOwnerBody,
			createBody: epicWithAssignee(`{"name":"someone.else","name":"token.owner"}`),
		},
		{
			name:         "assignee строкой",
			lookupStatus: http.StatusOK, lookupBody: tokenOwnerBody,
			createBody: epicWithAssignee(`"token.owner"`),
		},
		{
			name:         "assignee по accountId",
			lookupStatus: http.StatusOK, lookupBody: tokenOwnerBody,
			createBody: epicWithAssignee(`{"accountId":"token.owner"}`),
		},
		{
			name:         `name числом при владельце "1"`,
			lookupStatus: http.StatusOK, lookupBody: `{"name":"1"}`,
			createBody: epicWithAssignee(`{"name":1}`),
		},
		{
			name:         "assignee null",
			lookupStatus: http.StatusOK, lookupBody: tokenOwnerBody,
			createBody: epicWithAssignee(`null`),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			nextTransport := mocks.NewMockRoundTripper(ctrl)
			guardTransport, err := guard.New(allowedConfig, nextTransport)
			require.NoError(t, err)
			expectForwardedGet(t, nextTransport, tokenOwnerURL, tt.lookupStatus, lookupResponseBody(ctrl, tt.lookupBody, tt.lookupReadErr))
			lookupRequest, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tokenOwnerURL, nil)
			require.NoError(t, err)

			lookupResponse, err := guardTransport.RoundTrip(lookupRequest)

			if tt.wantLookupErr != nil {
				require.ErrorIs(t, err, tt.wantLookupErr)
				require.Nil(t, lookupResponse)
			} else {
				require.NoError(t, err)
				require.Equal(t, tt.lookupStatus, lookupResponse.StatusCode)
				require.Equal(t, tt.lookupBody, readAll(t, lookupResponse.Body))
				require.NoError(t, lookupResponse.Body.Close())
			}

			if tt.wantAllowed {
				expectForwarded(t, nextTransport, issueURL, tt.createBody)
			}
			createRequest, err := http.NewRequestWithContext(t.Context(), http.MethodPost, issueURL, strings.NewReader(tt.createBody))
			require.NoError(t, err)

			response, err := guardTransport.RoundTrip(createRequest)

			requireOutcome(t, tt.wantAllowed, response, err)
		})
	}
}

func lookupResponseBody(ctrl *gomock.Controller, body string, readErr error) io.ReadCloser {
	responseBody := mocks.NewMockReadCloser(ctrl)
	if readErr != nil {
		responseBody.EXPECT().Read(gomock.Any()).Return(0, readErr).AnyTimes()
	} else {
		responseBody.EXPECT().Read(gomock.Any()).DoAndReturn(strings.NewReader(body).Read).AnyTimes()
	}
	responseBody.EXPECT().Close().Return(nil)
	return responseBody
}

func TestRoundTripReturnsNextTransportError(t *testing.T) {
	errNetwork := errors.New("network down")
	nextTransport := mocks.NewMockRoundTripper(gomock.NewController(t))
	nextTransport.EXPECT().RoundTrip(gomock.Any()).Return(nil, errNetwork)
	guardTransport, err := guard.New(allowedConfig, nextTransport)
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, issueURL, strings.NewReader(epicBody))
	require.NoError(t, err)

	response, err := guardTransport.RoundTrip(request)

	require.ErrorIs(t, err, errNetwork)
	require.Nil(t, response)
}

func TestRoundTripForwardedGetBodyIgnoresIncomingGetBody(t *testing.T) {
	nextTransport := mocks.NewMockRoundTripper(gomock.NewController(t))
	expectForwarded(t, nextTransport, issueURL, epicBody)
	guardTransport, err := guard.New(allowedConfig, nextTransport)
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, issueURL, strings.NewReader(epicBody))
	require.NoError(t, err)
	request.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(`{"fields":{"project":{"key":"SECRET"}},"update":{}}`)), nil
	}

	response, err := guardTransport.RoundTrip(request)

	requireOutcome(t, true, response, err)
}

func TestRoundTripClosesRequestBody(t *testing.T) {
	reportBody := attachmentBody(t, "report.md", "# Отчёт")
	tests := []struct {
		name        string
		method      string
		url         string
		header      http.Header
		body        string
		wantAllowed bool
	}{
		{name: "пропущенное создание", method: http.MethodPost, url: issueURL, body: epicBody, wantAllowed: true},
		{name: "создание отклонено по методу", method: http.MethodPut, url: issueURL, body: epicBody},
		{name: "создание отклонено по телу", method: http.MethodPost, url: issueURL, body: `{"update":{}}`},
		{name: "пропущенное вложение", method: http.MethodPost, url: attachURL, header: attachmentHeader(), body: reportBody, wantAllowed: true},
		{name: "вложение отклонено по телу", method: http.MethodPost, url: attachURL, header: attachmentHeader(), body: `{"fields":{}}`},
		{name: "пропущенный комментарий", method: http.MethodPost, url: commentAPIURL, header: jsonHeader(), body: commentBody, wantAllowed: true},
		{name: "комментарий отклонён по телу", method: http.MethodPost, url: commentAPIURL, header: jsonHeader(), body: `{"body":"x","visibility":{}}`},
		{name: "правка комментария отклонена до проверки автора", method: http.MethodPut, url: commentItemURL, header: jsonHeader(), body: commentBody},
		{name: "пропущенная связь", method: http.MethodPost, url: issueLinkURL, header: jsonHeader(), body: blocksLinkBody, wantAllowed: true},
		{name: "связь отклонена по телу", method: http.MethodPost, url: issueLinkURL, header: jsonHeader(), body: linkBody(duplicateTypeRef, proj7790Ref, proj7791Ref)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			nextTransport := mocks.NewMockRoundTripper(ctrl)
			if tt.wantAllowed {
				expectForwarded(t, nextTransport, tt.url, tt.body)
			}
			bodyReader := strings.NewReader(tt.body)
			requestBody := mocks.NewMockReadCloser(ctrl)
			requestBody.EXPECT().Read(gomock.Any()).DoAndReturn(bodyReader.Read).AnyTimes()
			requestBody.EXPECT().Close().Return(nil)
			guardTransport, err := guard.New(withAllTools(), nextTransport)
			require.NoError(t, err)
			request, err := http.NewRequestWithContext(t.Context(), tt.method, tt.url, requestBody)
			require.NoError(t, err)
			if tt.header != nil {
				request.Header = tt.header
			}

			response, err := guardTransport.RoundTrip(request)

			requireOutcome(t, tt.wantAllowed, response, err)
		})
	}
}

func expectForwarded(t *testing.T, nextTransport *mocks.MockRoundTripper, wantURL, wantBody string) {
	t.Helper()
	nextTransport.EXPECT().RoundTrip(gomock.Any()).DoAndReturn(func(forwarded *http.Request) (*http.Response, error) {
		require.Equal(t, wantURL, forwarded.URL.String())
		require.Equal(t, wantBody, readAll(t, forwarded.Body))
		require.Equal(t, int64(len(wantBody)), forwarded.ContentLength)
		require.NotNil(t, forwarded.GetBody)
		retryBody, err := forwarded.GetBody()
		require.NoError(t, err)
		require.Equal(t, wantBody, readAll(t, retryBody))
		return &http.Response{StatusCode: http.StatusCreated, Body: http.NoBody}, nil
	})
}

func expectForwardedGet(t *testing.T, nextTransport *mocks.MockRoundTripper, wantURL string, status int, body io.ReadCloser) {
	t.Helper()
	nextTransport.EXPECT().RoundTrip(gomock.Any()).DoAndReturn(func(forwarded *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodGet, forwarded.Method)
		require.Equal(t, wantURL, forwarded.URL.String())
		require.True(t, forwarded.Body == nil || forwarded.Body == http.NoBody)
		return &http.Response{StatusCode: status, Body: body}, nil
	})
}

func readAll(t *testing.T, body io.Reader) string {
	t.Helper()
	data, err := io.ReadAll(body)
	require.NoError(t, err)
	return string(data)
}

func requireOutcome(t *testing.T, wantAllowed bool, response *http.Response, err error) {
	t.Helper()
	if wantAllowed {
		require.NoError(t, err)
		require.Equal(t, http.StatusCreated, response.StatusCode)
		return
	}
	requireForbidden(t, response, err)
}

func requireForbidden(t *testing.T, response *http.Response, err error) {
	t.Helper()
	require.ErrorIs(t, err, guard.ErrForbidden)
	require.Nil(t, response)
}
