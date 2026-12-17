package runtools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

const (
	issueActionCreate  = "nontica_create_issue"
	issueActionRun     = "nontica_run_issue"
	issueActionList    = "list_issues"
	issueActionUpdate  = "update_issue"
	issueActionGetTask = "get_task"

	issueSourceMarker     = "\n\n来源："
	issueTaskOutputLimit  = 4000
	issueInvalidIssueUUID = "issue_id must be a UUID"
	issueInvalidTaskUUID  = "task_id must be a UUID"
)

// Issues handles the issue and task-query surface shared by Pi and Codex.
func Issues(ctx context.Context, scope Scope, action string, input map[string]any, api CallAPI) (string, error) {
	if input == nil {
		input = map[string]any{}
	}
	switch strings.TrimSpace(action) {
	case issueActionCreate:
		return issueCreate(ctx, scope, input, api)
	case issueActionRun:
		return issueRun(ctx, scope, input, api)
	case issueActionList:
		return issueList(ctx, scope, input, api)
	case issueActionUpdate:
		return issueUpdate(ctx, input, api)
	case issueActionGetTask:
		return issueGetTask(ctx, input, api)
	default:
		return "", fmt.Errorf("unknown action %q", action)
	}
}

func issueCreate(ctx context.Context, scope Scope, input map[string]any, api CallAPI) (string, error) {
	sourceLine := issueSourceMarker + "run " + scope.TaskID
	if scope.ConversationID != "" {
		sourceLine = issueSourceMarker + "对话 " + scope.ConversationID
	}
	body := map[string]any{
		"project_id":       scope.ProjectID,
		"default_agent_id": scope.AgentID,
		"title":            strings.TrimSpace(issueStringOrEmpty(input["title"])),
		"description":      issueStringOrEmpty(input["description"]) + sourceLine,
	}
	raw, err := api(ctx, "POST", "/issues", body)
	if err != nil {
		return "", err
	}
	var response map[string]any
	if err := issueDecodeJSON(raw, &response); err != nil {
		return "", err
	}
	return "Created issue " + issueStringOrEmpty(response["id"]) +
		" (project " + scope.ProjectID + "). See it in the Issues page.", nil
}

func issueRun(ctx context.Context, scope Scope, input map[string]any, api CallAPI) (string, error) {
	displayID := strings.TrimSpace(issueStringOrEmpty(input["issue_id"]))
	if displayID == "" {
		return "", errors.New("issue_id is required")
	}
	pathID, err := issueCanonicalUUID(displayID, issueInvalidIssueUUID)
	if err != nil {
		return "", err
	}
	if issueUUIDEqual(pathID, scope.IssueID) {
		return "", errors.New("this run belongs to that issue; reply in your final message instead")
	}

	rawIssue, err := api(ctx, "GET", "/issues/"+pathID, nil)
	if err != nil {
		return "", err
	}
	var issue map[string]any
	if err = issueDecodeJSON(rawIssue, &issue); err != nil {
		return "", err
	}
	description := issueStringOrEmpty(issue["description"])
	if cut := strings.Index(description, issueSourceMarker); cut != -1 {
		description = description[:cut]
	}
	description = strings.TrimSpace(description)
	prompt := strings.TrimSpace(issueStringOrEmpty(input["prompt"]))
	if prompt == "" {
		prompt = "Run issue " + displayID + ": " + issueStringOrEmpty(issue["title"]) +
			"\n\n" + description
	}

	rawComment, err := api(ctx, "POST", "/issues/"+pathID+"/comments", map[string]any{
		"body":     prompt,
		"agent_id": scope.AgentID,
	})
	if err != nil {
		return "", err
	}
	comment := map[string]any{}
	trimmedComment := bytes.TrimSpace(rawComment)
	if len(trimmedComment) > 0 && string(trimmedComment) != "null" {
		if err := issueDecodeJSON(rawComment, &comment); err != nil {
			return "", err
		}
	}
	dispatch := issueStringOrEmpty(comment["dispatch"])
	if dispatch == "" {
		dispatch = "none"
	}
	if dispatch == "none" {
		return "Comment left on issue " + displayID, nil
	}
	runID := issueCommentRunID(comment["run"])
	if runID == "" {
		return "Run " + dispatch + " on issue " + displayID, nil
	}
	switch dispatch {
	case "queued":
		return "Started run " + runID + " on issue " + displayID +
			". Poll it with nontica_api get_task.", nil
	case "coalesced":
		return "Comment folded into the queued run " + runID + " on issue " + displayID + ".", nil
	case "steered":
		return "Comment folded into the running run " + runID + " on issue " + displayID +
			". Poll it with nontica_api get_task.", nil
	default:
		return "Run " + dispatch + " on issue " + displayID, nil
	}
}

func issueList(ctx context.Context, scope Scope, input map[string]any, api CallAPI) (string, error) {
	if !issueIsStringOrNullOrAbsent(input, "project_id") ||
		!issueIsStringOrNullOrAbsent(input, "status") {
		return "", errors.New("list_issues: project_id and status must be strings")
	}
	if !issueIsIntegerOrNull(input, "limit", 1) {
		return "", errors.New("list_issues: limit must be a positive integer")
	}
	if !issueIsIntegerOrNull(input, "offset", 0) {
		return "", errors.New("list_issues: offset must be a non-negative integer")
	}

	projectID := strings.TrimSpace(issueStringOrEmpty(input["project_id"]))
	if projectID == "" {
		projectID = scope.ProjectID
	}
	status := strings.TrimSpace(issueStringOrEmpty(input["status"]))
	params := make([]issueQueryParam, 0, 4)
	if projectID != "" {
		params = append(params, issueQueryParam{key: "project_id", value: projectID})
	}
	if status != "" {
		params = append(params, issueQueryParam{key: "status", value: status})
	}
	if limit, ok := issueIntegerFromInput(input["limit"]); ok {
		params = append(params, issueQueryParam{key: "limit", value: limit})
	}
	if offset, ok := issueIntegerFromInput(input["offset"]); ok {
		params = append(params, issueQueryParam{key: "offset", value: offset})
	}
	path := "/issues"
	if len(params) > 0 {
		path += "?" + issueEncodeQuery(params)
	}

	raw, err := api(ctx, "GET", path, nil)
	if err != nil {
		return "", err
	}
	var response struct {
		Issues json.RawMessage `json:"issues"`
	}
	if err := issueDecodeJSON(raw, &response); err != nil {
		return "", err
	}
	var issues []map[string]any
	trimmedIssues := bytes.TrimSpace(response.Issues)
	if len(trimmedIssues) > 0 && trimmedIssues[0] == '[' {
		if err := issueDecodeJSON(trimmedIssues, &issues); err != nil {
			return "", err
		}
	}
	if len(issues) == 0 {
		scoped := projectID != ""
		switch {
		case scoped && status != "":
			return "No " + status + " issues in this project.", nil
		case scoped:
			return "No issues in this project.", nil
		case status != "":
			return "No " + status + " issues in this workspace.", nil
		default:
			return "No issues in this workspace.", nil
		}
	}

	lines := make([]string, 0, len(issues))
	for _, issue := range issues {
		autoRun := "off"
		if issueTruthy(issue["auto_run"]) {
			autoRun = "on"
		}
		line := issueStringOrEmpty(issue["id"]) + " — [" + issueStringOrEmpty(issue["status"]) + "] " +
			issueStringOrEmpty(issue["title"]) + " — auto_run=" + autoRun
		if project := issueStringOrEmpty(issue["project_id"]); project != "" && scope.ProjectID == "" {
			line += " — project " + project
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), nil
}

func issueUpdate(ctx context.Context, input map[string]any, api CallAPI) (string, error) {
	if !issueHasText(input, "issue_id") {
		return "", errors.New("update_issue requires: issue_id (string)")
	}
	if !issueIsStringOrNullOrAbsent(input, "title") ||
		!issueIsStringOrNullOrAbsent(input, "description") ||
		!issueIsStringOrNullOrAbsent(input, "status") ||
		!issueIsStringOrNullOrAbsent(input, "default_agent_id") {
		return "", errors.New("update_issue: title, description, status and default_agent_id must be strings")
	}
	if !issueIsBoolOrNullOrAbsent(input, "auto_run") {
		return "", errors.New("update_issue: auto_run must be a boolean")
	}
	displayID := strings.TrimSpace(input["issue_id"].(string))
	pathID, err := issueCanonicalUUID(displayID, issueInvalidIssueUUID)
	if err != nil {
		return "", err
	}
	if cwd, exists := input["cwd"]; exists && cwd != nil {
		return "", errors.New("update_issue: cwd is derived from the project and cannot be changed")
	}

	body := make(map[string]any, 5)
	if value, exists := input["title"]; exists && value != nil {
		body["title"] = value.(string)
	}
	if value, exists := input["description"]; exists && value != nil {
		body["description"] = value.(string)
	}
	if value, exists := input["status"]; exists && value != nil {
		body["status"] = value.(string)
	}
	if value, exists := input["default_agent_id"]; exists && value != nil {
		body["default_agent_id"] = value.(string)
	}
	if value, exists := input["auto_run"]; exists && value != nil {
		body["auto_run"] = value.(bool)
	}
	if len(body) == 0 {
		return "", errors.New("nothing to update: pass title, description, status, default_agent_id or auto_run")
	}
	if _, err := api(ctx, "PATCH", "/issues/"+pathID, body); err != nil {
		return "", err
	}

	text := "Updated issue " + displayID
	if _, ok := body["title"]; ok {
		text += "; title updated"
	}
	if description, ok := body["description"].(string); ok {
		if description == "" {
			text += "; description cleared"
		} else {
			text += "; description updated"
		}
	}
	if status, ok := body["status"].(string); ok {
		text += "; status=" + status
	}
	if agentID, ok := body["default_agent_id"].(string); ok {
		if agentID == "" {
			text += "; default_agent_id unset"
		} else {
			text += "; default_agent_id=" + agentID
		}
	}
	if autoRun, ok := body["auto_run"].(bool); ok {
		text += "; auto_run=" + strconv.FormatBool(autoRun)
	}
	return text + ".", nil
}

func issueGetTask(ctx context.Context, input map[string]any, api CallAPI) (string, error) {
	if !issueHasText(input, "task_id") {
		return "", errors.New("get_task requires: task_id (string)")
	}
	pathID, err := issueCanonicalUUID(input["task_id"].(string), issueInvalidTaskUUID)
	if err != nil {
		return "", err
	}
	raw, err := api(ctx, "GET", "/tasks/"+pathID, nil)
	if err != nil {
		return "", err
	}
	var task map[string]any
	if err := issueDecodeJSON(raw, &task); err != nil {
		return "", err
	}
	return issueRenderTask(task), nil
}

func issueRenderTask(task map[string]any) string {
	status := issueStringOrEmpty(task["status"])
	head := "task " + issueStringOrEmpty(task["id"]) + " — " + status +
		" — source=" + issueStringOrEmpty(task["source"]) +
		" — agent=" + issueStringOrEmpty(task["agent_id"])
	if issueID := issueStringOrEmpty(task["issue_id"]); issueID != "" {
		head += " — issue=" + issueID
	}
	attempt := issueFloatValue(task["attempt"])
	maxAttempts := issueFloatValue(task["max_attempts"])
	if attempt > 1 || maxAttempts > 1 {
		head += " — attempt " + issueNumberText(task["attempt"]) + "/" + issueNumberText(task["max_attempts"])
	}
	terminal := status == "completed" || status == "failed" || status == "cancelled"
	if !terminal {
		return head + "\nStill running; poll again later with get_task."
	}

	lines := []string{head}
	failureReason := issueStringOrEmpty(task["failure_reason"])
	errorText := issueStringOrEmpty(task["error"])
	if status == "failed" && (failureReason != "" || errorText != "") {
		reason := failureReason
		if reason == "" {
			reason = "unknown"
		}
		line := "failed: " + reason
		if errorText != "" {
			line += " — " + errorText
		}
		lines = append(lines, line)
	}
	if status == "cancelled" {
		line := "cancelled"
		if errorText != "" {
			line += ": " + errorText
		}
		lines = append(lines, line+".")
	}
	output := ""
	if result, ok := task["result"].(map[string]any); ok {
		if value, ok := result["output"].(string); ok {
			output = value
		}
	}
	if output != "" {
		runes := []rune(output)
		shown := output
		if len(runes) > issueTaskOutputLimit {
			shown = string(runes[:issueTaskOutputLimit])
		}
		lines = append(lines, "output:\n"+shown)
		if len(runes) > issueTaskOutputLimit {
			lines = append(lines, fmt.Sprintf(
				"[output truncated: %d chars total; the full report is in the task's run_result comment on the issue]",
				len(runes),
			))
		}
	} else if status == "completed" {
		lines = append(lines, "(no output)")
	}
	return strings.Join(lines, "\n")
}

type issueQueryParam struct {
	key   string
	value string
}

func issueEncodeQuery(params []issueQueryParam) string {
	parts := make([]string, 0, len(params))
	for _, param := range params {
		parts = append(parts, url.QueryEscape(param.key)+"="+url.QueryEscape(param.value))
	}
	return strings.Join(parts, "&")
}

func issueDecodeJSON(raw []byte, dst any) error {
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("decode nontica response: %w", err)
	}
	return nil
}

func issueCanonicalUUID(raw, message string) (string, error) {
	parsed, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", errors.New(message)
	}
	return parsed.String(), nil
}

func issueUUIDEqual(canonical, raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	parsed, err := uuid.Parse(strings.TrimSpace(raw))
	return err == nil && parsed.String() == canonical
}

func issueCommentRunID(value any) string {
	run, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	return issueStringOrEmpty(run["id"])
}

func issueHasText(input map[string]any, key string) bool {
	value, ok := input[key].(string)
	return ok && strings.TrimSpace(value) != ""
}

func issueIsStringOrNullOrAbsent(input map[string]any, key string) bool {
	value, exists := input[key]
	if !exists || value == nil {
		return true
	}
	_, ok := value.(string)
	return ok
}

func issueIsBoolOrNullOrAbsent(input map[string]any, key string) bool {
	value, exists := input[key]
	if !exists || value == nil {
		return true
	}
	_, ok := value.(bool)
	return ok
}

func issueIsIntegerOrNull(input map[string]any, key string, min float64) bool {
	value, exists := input[key]
	if !exists || value == nil {
		return true
	}
	number, _, ok := issueIntegerValue(value)
	return ok && number >= min
}

func issueIntegerFromInput(value any) (string, bool) {
	_, text, ok := issueIntegerValue(value)
	return text, ok
}

func issueIntegerValue(value any) (float64, string, bool) {
	var number float64
	switch typed := value.(type) {
	case float64:
		number = typed
	case float32:
		number = float64(typed)
	case int:
		number = float64(typed)
	case int8:
		number = float64(typed)
	case int16:
		number = float64(typed)
	case int32:
		number = float64(typed)
	case int64:
		number = float64(typed)
	case uint:
		number = float64(typed)
	case uint8:
		number = float64(typed)
	case uint16:
		number = float64(typed)
	case uint32:
		number = float64(typed)
	case uint64:
		number = float64(typed)
	case json.Number:
		parsed, err := strconv.ParseFloat(string(typed), 64)
		if err != nil {
			return 0, "", false
		}
		number = parsed
	case string:
		parsed, ok := issueParseNumberString(typed)
		if !ok {
			return 0, "", false
		}
		number = parsed
	default:
		return 0, "", false
	}
	if math.IsNaN(number) || math.IsInf(number, 0) || math.Trunc(number) != number {
		return 0, "", false
	}
	if number == 0 {
		return 0, "0", true
	}
	return number, strconv.FormatFloat(number, 'f', -1, 64), true
}

func issueParseNumberString(raw string) (float64, bool) {
	// Keep issue pagination syntax identical to the management tools,
	// including rejecting Go-style digit separators such as "1_0".
	return mgmtParseNumberString(raw)
}

func issueFloatValue(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case float32:
		return float64(typed)
	case int:
		return float64(typed)
	case int8:
		return float64(typed)
	case int16:
		return float64(typed)
	case int32:
		return float64(typed)
	case int64:
		return float64(typed)
	case uint:
		return float64(typed)
	case uint8:
		return float64(typed)
	case uint16:
		return float64(typed)
	case uint32:
		return float64(typed)
	case uint64:
		return float64(typed)
	case json.Number:
		number, err := strconv.ParseFloat(string(typed), 64)
		if err == nil {
			return number
		}
	case string:
		number, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err == nil {
			return number
		}
	}
	return 0
}

func issueNumberText(value any) string {
	switch typed := value.(type) {
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(typed), 'f', -1, 32)
	case int:
		return strconv.Itoa(typed)
	case int8:
		return strconv.FormatInt(int64(typed), 10)
	case int16:
		return strconv.FormatInt(int64(typed), 10)
	case int32:
		return strconv.FormatInt(int64(typed), 10)
	case int64:
		return strconv.FormatInt(typed, 10)
	case uint:
		return strconv.FormatUint(uint64(typed), 10)
	case uint8:
		return strconv.FormatUint(uint64(typed), 10)
	case uint16:
		return strconv.FormatUint(uint64(typed), 10)
	case uint32:
		return strconv.FormatUint(uint64(typed), 10)
	case uint64:
		return strconv.FormatUint(typed, 10)
	case json.Number:
		return string(typed)
	case string:
		return typed
	default:
		return issueStringOrEmpty(value)
	}
}

func issueStringOrEmpty(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if !typed {
			return ""
		}
		return "true"
	case float64:
		if typed == 0 || math.IsNaN(typed) {
			return ""
		}
		return strconv.FormatFloat(typed, 'g', -1, 64)
	case float32:
		if typed == 0 || math.IsNaN(float64(typed)) {
			return ""
		}
		return strconv.FormatFloat(float64(typed), 'g', -1, 32)
	case int:
		if typed == 0 {
			return ""
		}
		return strconv.Itoa(typed)
	case int8:
		if typed == 0 {
			return ""
		}
		return strconv.FormatInt(int64(typed), 10)
	case int16:
		if typed == 0 {
			return ""
		}
		return strconv.FormatInt(int64(typed), 10)
	case int32:
		if typed == 0 {
			return ""
		}
		return strconv.FormatInt(int64(typed), 10)
	case int64:
		if typed == 0 {
			return ""
		}
		return strconv.FormatInt(typed, 10)
	case uint:
		if typed == 0 {
			return ""
		}
		return strconv.FormatUint(uint64(typed), 10)
	case uint8:
		if typed == 0 {
			return ""
		}
		return strconv.FormatUint(uint64(typed), 10)
	case uint16:
		if typed == 0 {
			return ""
		}
		return strconv.FormatUint(uint64(typed), 10)
	case uint32:
		if typed == 0 {
			return ""
		}
		return strconv.FormatUint(uint64(typed), 10)
	case uint64:
		if typed == 0 {
			return ""
		}
		return strconv.FormatUint(typed, 10)
	case json.Number:
		number, err := strconv.ParseFloat(string(typed), 64)
		if err == nil {
			return issueStringOrEmpty(number)
		}
		return string(typed)
	default:
		return fmt.Sprint(typed)
	}
}

func issueTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0 && !math.IsNaN(typed)
	case float32:
		return typed != 0 && !math.IsNaN(float64(typed))
	case int:
		return typed != 0
	case int8:
		return typed != 0
	case int16:
		return typed != 0
	case int32:
		return typed != 0
	case int64:
		return typed != 0
	case uint:
		return typed != 0
	case uint8:
		return typed != 0
	case uint16:
		return typed != 0
	case uint32:
		return typed != 0
	case uint64:
		return typed != 0
	case json.Number:
		number, err := strconv.ParseFloat(string(typed), 64)
		return err == nil && number != 0 && !math.IsNaN(number)
	default:
		return true
	}
}
