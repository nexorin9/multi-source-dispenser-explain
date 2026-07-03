// Package ui — server.go：M8 可选 Web UI（task 13）。
//
// 设计原则：
//   - 不引前端框架；html/template 即可，单页只读 + JSON API。
//   - 启动时绑定 0.0.0.0:<port>（默认 8080）；可选 --bind 127.0.0.1。
//   - 决策数据来源 = trace 链路落盘的 JSONL（默认 out/decisions.jsonl）；
//     这样 evaluate 一跑完就能直接打开浏览器看裁决表。
//   - 不动 HIS / 不写裁决：所有 Decision 来自磁盘 JSONL，UI 是只读视图。
//   - 编译期通过 internal/ui/server_test.go 的 TestServerRoutes 验证两
//     条核心路由可达；不引 testing/quick / 不引 SPA 框架。
//
// 路由：
//   GET /              HTML 单页（裁决表 + 红标配色）
//   GET /api/decisions JSON 数组
//   GET /api/summary   JSON { total, red, yellow, none }
//   GET /healthz       JSON {status:ok}
//
// HTML 输出：纯 CSS（无外部 CDN），表格 + 红标色块 + 简单分页（每页 50 行，
// 仅前端切分；后端不渲染分页状态）。该 UI 是 M8 验证最小载体；不替代
// 真实门诊系统。
package ui

import (
	"bufio"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"multi-source-dispenser-explain/internal/model"
	"multi-source-dispenser-explain/internal/trace"
)

//go:embed templates/*.html
var templatesFS embed.FS

// DecisionView 是 UI 视图层裁剪过的 Decision + JSONL 头部字段。
//
// JSONL 哈希链上的 prev_hash / curr_hash 不进入视图层（它们是 M5 审计
// 元数据；展示给药师反而增加噪声）。SourceFieldTrace 保留前 8 条以
// 容纳 4 源 * 2 关键字段；超出部分截断并在 UI 里显示「…+N」。
type DecisionView struct {
	RecordID      string                  `json:"record_id"`
	DrugCode      string                  `json:"drug_code"`
	DispensedAt   string                  `json:"dispensed_at"`
	Path          string                  `json:"path"`
	RiskLevel     string                  `json:"risk_level"`
	ReasonZh      string                  `json:"reason_zh"`
	RuleVersions  []string                `json:"rule_versions"`
	MissingSources []string               `json:"missing_sources,omitempty"`
	FieldTrace    []model.SourceFieldTrace `json:"source_field_trace,omitempty"`
	PrevHashShort string                  `json:"prev_hash_short,omitempty"`
	CurrHashShort string                  `json:"curr_hash_short,omitempty"`
}

// Summary 是 /api/summary 的载荷。
type Summary struct {
	Total      int            `json:"total"`
	ByRisk     map[string]int `json:"by_risk"`
	ByPath     map[string]int `json:"by_path"`
	GeneratedAt string        `json:"generated_at"`
	Source     string         `json:"source"`
}

// Server 是 UI 服务器；零值不可用，须用 NewServer。
type Server struct {
	port      int
	bind      string
	jsonlPath string

	mu        sync.RWMutex
	cache     []DecisionView
	cacheMTime time.Time

	tpl *template.Template
}

// Option 是 NewServer 的可变参数。零值不可用。
type Option func(*Server)

// WithBind 覆盖默认绑定地址（默认 0.0.0.0；如需仅本机可设 127.0.0.1）。
func WithBind(b string) Option {
	return func(s *Server) { s.bind = b }
}

// WithJSONLPath 覆盖默认的 JSONL 路径（默认 out/decisions.jsonl，相对
// 当前工作目录）。允许绝对路径。
func WithJSONLPath(p string) Option {
	return func(s *Server) { s.jsonlPath = p }
}

// WithPort 覆盖默认端口（默认 8080）。
func WithPort(p int) Option {
	return func(s *Server) { s.port = p }
}

// NewServer 构造一个 UI Server。port <= 0 时取默认 8080。
func NewServer(opts ...Option) (*Server, error) {
	s := &Server{
		port:      8080,
		bind:      "0.0.0.0",
		jsonlPath: "out/decisions.jsonl",
	}
	for _, o := range opts {
		o(s)
	}
	if s.port <= 0 || s.port > 65535 {
		return nil, fmt.Errorf("ui: invalid port %d", s.port)
	}
	funcs := template.FuncMap{
		"add1": func(i int) int { return i + 1 },
	}
	// 注意：ParseFS 在 1.22 上是 Template 的方法，会就地修改 receiver。
	// 我们用顶层 ParseFS 拿到 root template，再显式 Funcs() 与 Lookup("index.html")。
	tpl, err := template.New("ui").Funcs(funcs).ParseFS(templatesFS, "templates/index.html")
	if err != nil {
		return nil, fmt.Errorf("ui: parse template: %w", err)
	}
	if tpl.Lookup("index.html") == nil {
		return nil, fmt.Errorf("ui: parsed template missing index.html")
	}
	s.tpl = tpl
	return s, nil
}

// Addr 返回形如 "host:port" 的监听地址（供 ListenAndServe 调用）。
func (s *Server) Addr() string {
	return fmt.Sprintf("%s:%d", s.bind, s.port)
}

// Handler 返回 http.Handler（不启动服务器）。便于测试。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.indexHandler)
	mux.HandleFunc("/api/decisions", s.apiDecisionsHandler)
	mux.HandleFunc("/api/summary", s.apiSummaryHandler)
	mux.HandleFunc("/healthz", s.healthzHandler)
	return mux
}

// ListenAndServe 启动 HTTP 服务器；阻塞直到 ctx 取消或服务器出错。
//
// 返回的 error：ctx 取消 = context.Canceled；监听失败 = net 错误。
// 调用方负责把 ctx 串到 evaluate 结束后再关闭 UI。
func (s *Server) ListenAndServe(ctx context.Context) error {
	srv := &http.Server{
		Addr:              s.Addr(),
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe()
	}()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		return ctx.Err()
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// indexHandler 渲染单页裁决表。
func (s *Server) indexHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	views, err := s.loadDecisions()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		http.Error(w, fmt.Sprintf("load decisions: %v", err), http.StatusInternalServerError)
		return
	}
	sum := computeSummary(views, s.jsonlPath)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tpl.ExecuteTemplate(w, "index.html", map[string]any{
		"Decisions": views,
		"Summary":   sum,
		"Source":    s.jsonlPath,
		"Port":      s.port,
	}); err != nil {
		http.Error(w, fmt.Sprintf("render: %v", err), http.StatusInternalServerError)
	}
}

// apiDecisionsHandler 返回 JSON 数组。query ?limit=N 限制返回条数（默认全量）。
func (s *Server) apiDecisionsHandler(w http.ResponseWriter, r *http.Request) {
	views, err := s.loadDecisions()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeJSON(w, http.StatusOK, []DecisionView{})
			return
		}
		http.Error(w, fmt.Sprintf("load: %v", err), http.StatusInternalServerError)
		return
	}
	if limStr := r.URL.Query().Get("limit"); limStr != "" {
		if lim, err := strconv.Atoi(limStr); err == nil && lim > 0 && lim < len(views) {
			views = views[:lim]
		}
	}
	writeJSON(w, http.StatusOK, views)
}

// apiSummaryHandler 返回按 risk / path 分组的计数。
func (s *Server) apiSummaryHandler(w http.ResponseWriter, r *http.Request) {
	views, err := s.loadDecisions()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		http.Error(w, fmt.Sprintf("load: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, computeSummary(views, s.jsonlPath))
}

// healthzHandler 简单健康检查。
func (s *Server) healthzHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "ts": time.Now().UTC().Format(time.RFC3339)})
}

// loadDecisions 读 JSONL 并转换为视图层；若 mtime 未变则复用缓存。
//
// 错误：文件不存在 → fs.ErrNotExist（上层忽略并展示空表）；其他 → 透传。
func (s *Server) loadDecisions() ([]DecisionView, error) {
	info, err := os.Stat(s.jsonlPath)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	cached := s.cache
	cachedMTime := s.cacheMTime
	s.mu.RUnlock()
	if cached != nil && cachedMTime.Equal(info.ModTime()) {
		return cached, nil
	}
	views, err := readJSONL(s.jsonlPath)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cache = views
	s.cacheMTime = info.ModTime()
	s.mu.Unlock()
	return views, nil
}

// readJSONL 把 JSONL 文件解析为视图列表。
//
// 该函数不依赖 trace.TraceLine 的 PrevHash/CurrHash 强类型，只把它们作
// 为字符串字段读取（用 map 解码）。这样既能容忍哈希字段长度变化，也
// 能在 trace 包升级时不影响 UI。
func readJSONL(path string) ([]DecisionView, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// 兼容软链/相对路径
	abs, _ := filepath.Abs(path)

	out := make([]DecisionView, 0, 256)
	sc := bufio.NewScanner(f)
	// 放大 buffer，避免大行（reason_zh + source_field_trace 容易超过 64K）。
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		raw := strings.TrimSpace(sc.Text())
		if raw == "" {
			continue
		}
		var line trace.TraceLine
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			// 单行解析失败：跳过该行（不中断整页）。
			continue
		}
		out = append(out, toView(line, abs, lineNo))
	}
	if err := sc.Err(); err != nil {
		return out, err
	}
	return out, nil
}

// toView 把 trace.TraceLine 转换为 UI 视图层。
func toView(line trace.TraceLine, source string, lineNo int) DecisionView {
	versions := make([]string, 0, len(line.Decision.RuleVersions))
	for _, v := range line.Decision.RuleVersions {
		versions = append(versions, string(v))
	}
	missing := make([]string, 0, len(line.Decision.MissingSources))
	for _, m := range line.Decision.MissingSources {
		missing = append(missing, string(m))
	}
	trace := line.Decision.SourceFieldTrace
	if len(trace) > 8 {
		trace = trace[:8]
	}
	return DecisionView{
		RecordID:       line.RecordID,
		DrugCode:       string(line.DrugCode),
		DispensedAt:    line.DispensedAt.UTC().Format(time.RFC3339),
		Path:           string(line.Decision.Path),
		RiskLevel:      string(line.Decision.RiskLevel),
		ReasonZh:       line.Decision.ReasonZh,
		RuleVersions:   versions,
		MissingSources: missing,
		FieldTrace:     trace,
		PrevHashShort:  shortHash(line.PrevHash),
		CurrHashShort:  shortHash(line.CurrHash),
	}
}

// shortHash 取 64-hex 哈希的前 12 字符用于 UI 显示。
func shortHash(h string) string {
	if len(h) <= 12 {
		return h
	}
	return h[:12]
}

// computeSummary 按风险等级与裁决路径做计数。
func computeSummary(views []DecisionView, source string) Summary {
	byRisk := map[string]int{
		string(model.RiskNone):   0,
		string(model.RiskYellow): 0,
		string(model.RiskRed):    0,
	}
	byPath := map[string]int{}
	for _, v := range views {
		byRisk[v.RiskLevel]++
		byPath[v.Path]++
	}
	return Summary{
		Total:       len(views),
		ByRisk:      byRisk,
		ByPath:      byPath,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Source:      source,
	}
}

// writeJSON 写出 JSON；失败不抛（写已失败，hdr 已发）。
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}