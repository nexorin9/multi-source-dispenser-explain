package logger

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseLevel(t *testing.T) {
	cases := []struct {
		in   string
		want Level
	}{
		{"debug", LevelDebug},
		{"info", LevelInfo},
		{"warn", LevelWarn},
		{"error", LevelError},
		{"", LevelInfo},     // 未知值回退 info
		{"trace", LevelInfo}, // 未知值回退 info
	}
	for _, c := range cases {
		got := ParseLevel(c.in)
		assert.Equalf(t, c.want, got, "ParseLevel(%q)", c.in)
	}
}

func TestLogger_TextFormat(t *testing.T) {
	var buf bytes.Buffer
	l := NewWithWriter("info", false, &buf)
	l.Info("hello", F("k1", "v1"))
	out := buf.String()
	assert.Contains(t, out, "info")
	assert.Contains(t, out, "hello")
	assert.Contains(t, out, "k1=v1")
}

func TestLogger_JSONFormat(t *testing.T) {
	var buf bytes.Buffer
	l := NewWithWriter("info", true, &buf)
	l.Warn("json-line", F("count", 3))
	line := strings.TrimSpace(buf.String())
	var rec map[string]any
	require.NoError(t, json.Unmarshal([]byte(line), &rec))
	assert.Equal(t, "warn", rec["level"])
	assert.Equal(t, "json-line", rec["msg"])
	// JSON 把 int 解析为 float64
	assert.Equal(t, float64(3), rec["count"])
}

func TestLogger_LevelFilter(t *testing.T) {
	var buf bytes.Buffer
	l := NewWithWriter("warn", false, &buf)
	l.Debug("should-be-dropped")
	l.Info("also-dropped")
	l.Warn("kept")
	l.Error("kept-too")
	out := buf.String()
	assert.NotContains(t, out, "should-be-dropped")
	assert.NotContains(t, out, "also-dropped")
	assert.Contains(t, out, "kept")
	assert.Contains(t, out, "kept-too")
}

func TestLogger_NoFields(t *testing.T) {
	var buf bytes.Buffer
	l := NewWithWriter("info", false, &buf)
	l.Info("plain")
	out := buf.String()
	assert.Contains(t, out, "info")
	assert.Contains(t, out, "plain")
}
