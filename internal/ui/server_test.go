// Package ui — server_test.go：M8 UI 路由编译 + 路由可达测试。
//
// 覆盖（task 13 spec）：
//   - 路由 /healthz 返回 200 + status:ok
//   - 路由 /api/summary 在 JSONL 不存在时仍返回 200 + 空 summary
//   - 路由 /api/decisions 在 JSONL 不存在时返回 200 + 空数组
//   - 路由 / 返回 200 + text/html + 包含「multi-source-dispenser-explain」字样
//   - 不存在路径返回 404
//
// 不引 testing/quick；每个用例都是确定性 assert。
package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	// 把 JSONL 路径指向一个不存在的文件 — loadDecisions 应返回 fs.ErrNotExist，
	// 但 indexHandler 仍渲染空表（覆盖 empty 分支）。
	s, err := NewServer(WithPort(18080), WithJSONLPath("/tmp/ui-test-nonexistent-decisions.jsonl"))
	require.NoError(t, err)
	return s
}

func TestServer_Healthz(t *testing.T) {
	s := newTestServer(t)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	s.Handler().ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `"status":"ok"`)
}

func TestServer_IndexRendersEmpty(t *testing.T) {
	s := newTestServer(t)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	s.Handler().ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
	assert.Contains(t, w.Body.String(), "multi-source-dispenser-explain")
	// JSONL 不存在时显示 empty 分支文案
	assert.Contains(t, w.Body.String(), "暂无裁决数据")
}

func TestServer_NotFound(t *testing.T) {
	s := newTestServer(t)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/no-such-path", nil)
	s.Handler().ServeHTTP(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServer_APIDecisionsEmpty(t *testing.T) {
	s := newTestServer(t)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/decisions", nil)
	s.Handler().ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	body := strings.TrimSpace(w.Body.String())
	assert.Equal(t, "[]", body)
}

func TestServer_APISummaryEmpty(t *testing.T) {
	s := newTestServer(t)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/summary", nil)
	s.Handler().ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	var sum Summary
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sum))
	assert.Equal(t, 0, sum.Total)
	assert.Equal(t, 0, sum.ByRisk["red"])
	assert.Equal(t, 0, sum.ByRisk["yellow"])
	assert.Equal(t, 0, sum.ByRisk["none"])
}

func TestServer_NewServerInvalidPort(t *testing.T) {
	_, err := NewServer(WithPort(0))
	assert.Error(t, err)
	_, err = NewServer(WithPort(70000))
	assert.Error(t, err)
}

func TestServer_Addr(t *testing.T) {
	s, err := NewServer(WithPort(9123), WithBind("127.0.0.1"))
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:9123", s.Addr())
}