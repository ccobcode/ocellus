package plugin

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// 会话经 ocellus__survey_* 看组织的测绘作业, 看详情并停止在途作业; 跨组织的作业不可见.
func TestSurveyToolsListGetAndCancel(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	org := h.org(t, "SurveyTools")
	env := &stubToolEnv{sessionID: 7, workspaceID: org.ID, outputLimit: 8000}
	p := h.p

	// 登记一个域名主机, Ocellus 为它排一个排队中的测绘作业.
	if res := call(t, p.hostRegisterTool(), env, map[string]any{"target": "example.com"}); res.IsError {
		t.Fatalf("host_register: %s", res.Output)
	}

	// survey_list 列出这个作业.
	var list struct {
		Items []struct {
			ID     int64  `json:"id"`
			Host   string `json:"host"`
			Status string `json:"status"`
		} `json:"items"`
		Total int `json:"total"`
	}
	res := call(t, p.surveyListTool(), env, map[string]any{})
	if res.IsError {
		t.Fatalf("survey_list: %s", res.Output)
	}
	if err := json.Unmarshal([]byte(res.Output), &list); err != nil {
		t.Fatalf("decode survey_list: %v (%s)", err, res.Output)
	}
	if list.Total < 1 || len(list.Items) < 1 || list.Items[0].Host != "example.com" {
		t.Fatalf("survey_list did not return the example.com survey: %s", res.Output)
	}
	id := list.Items[0].ID

	// survey_get 给出作业与它的节点任务 (不含跳板, 网桥等基础设施字段).
	getRes := call(t, p.surveyGetTool(), env, map[string]any{"id": strconv.FormatInt(id, 10)})
	if getRes.IsError {
		t.Fatalf("survey_get: %s", getRes.Output)
	}
	if strings.Contains(getRes.Output, "bridge_id") || strings.Contains(getRes.Output, "\"route\"") {
		t.Fatalf("survey_get leaked task routing internals: %s", getRes.Output)
	}

	// 另一个组织的会话看不到这个作业.
	other := h.org(t, "SurveyToolsOther")
	otherEnv := &stubToolEnv{sessionID: 8, workspaceID: other.ID, outputLimit: 8000}
	if denied := call(t, p.surveyGetTool(), otherEnv, map[string]any{"id": strconv.FormatInt(id, 10)}); !denied.IsError {
		t.Fatalf("survey_get should refuse another organization's survey, got: %s", denied.Output)
	}

	// survey_cancel 停止在途作业, 记为失败.
	var cancelled struct {
		Survey struct {
			Status string `json:"status"`
		} `json:"survey"`
	}
	cancelRes := call(t, p.surveyCancelTool(), env, map[string]any{"id": strconv.FormatInt(id, 10)})
	if cancelRes.IsError {
		t.Fatalf("survey_cancel: %s", cancelRes.Output)
	}
	if err := json.Unmarshal([]byte(cancelRes.Output), &cancelled); err != nil {
		t.Fatalf("decode survey_cancel: %v (%s)", err, cancelRes.Output)
	}
	if cancelled.Survey.Status != "failed" {
		t.Fatalf("after cancel the survey should be failed, got %q", cancelled.Survey.Status)
	}
}
