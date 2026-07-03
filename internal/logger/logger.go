// Package logger 提供简洁的结构化日志器。
// 支持 level=info|debug|warn|error，json 或 text 切换。
// 写入 io.Writer（默认 stderr），无任何外部依赖。
package logger

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

// Level 日志级别
type Level string

const (
	LevelDebug Level = "debug"
	LevelInfo  Level = "info"
	LevelWarn  Level = "warn"
	LevelError Level = "error"
)

// ParseLevel 解析字符串为 Level，未知值回退为 info
func ParseLevel(s string) Level {
	switch Level(s) {
	case LevelDebug, LevelInfo, LevelWarn, LevelError:
		return Level(s)
	default:
		return LevelInfo
	}
}

// Formatter 决定输出格式
type Formatter string

const (
	FormatterText Formatter = "text"
	FormatterJSON Formatter = "json"
)

// Logger 结构化日志器
type Logger struct {
	mu        sync.Mutex
	level     Level
	formatter Formatter
	out       io.Writer
}

// New 创建 Logger
// level: info|debug|warn|error
// json: true=JSON 格式；false=text 格式
func New(level string, jsonFormat bool) *Logger {
	l := &Logger{
		level:     ParseLevel(level),
		formatter: FormatterText,
		out:       os.Stderr,
	}
	if jsonFormat {
		l.formatter = FormatterJSON
	}
	return l
}

// NewWithWriter 自定义 Writer 的工厂（便于测试注入）
func NewWithWriter(level string, jsonFormat bool, out io.Writer) *Logger {
	l := New(level, jsonFormat)
	if out != nil {
		l.out = out
	}
	return l
}

// shouldEmit 内部判断是否需要输出该级别
func (l *Logger) shouldEmit(level Level) bool {
	order := map[Level]int{LevelDebug: 0, LevelInfo: 1, LevelWarn: 2, LevelError: 3}
	return order[level] >= order[l.level]
}

// emit 实际写出一行日志
func (l *Logger) emit(level Level, msg string, fields map[string]any) {
	if !l.shouldEmit(level) {
		return
	}
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.formatter == FormatterJSON {
		record := map[string]any{
			"ts":    ts,
			"level": string(level),
			"msg":   msg,
		}
		for k, v := range fields {
			record[k] = v
		}
		b, err := json.Marshal(record)
		if err != nil {
			// 退化输出
			fmt.Fprintf(l.out, "{\"ts\":%q,\"level\":%q,\"msg\":%q,\"logger_error\":%q}\n", ts, string(level), msg, err.Error())
			return
		}
		fmt.Fprintln(l.out, string(b))
		return
	}
	// text 格式
	if len(fields) == 0 {
		fmt.Fprintf(l.out, "%s %s %s\n", ts, level, msg)
		return
	}
	parts := ""
	first := true
	for k, v := range fields {
		if !first {
			parts += " "
		}
		parts += fmt.Sprintf("%s=%v", k, v)
		first = false
	}
	fmt.Fprintf(l.out, "%s %s %s %s\n", ts, level, msg, parts)
}

// Debug 输出 debug 级日志
func (l *Logger) Debug(msg string, fields ...Field) {
	l.emit(LevelDebug, msg, fieldsToMap(fields))
}

// Info 输出 info 级日志
func (l *Logger) Info(msg string, fields ...Field) {
	l.emit(LevelInfo, msg, fieldsToMap(fields))
}

// Warn 输出 warn 级日志
func (l *Logger) Warn(msg string, fields ...Field) {
	l.emit(LevelWarn, msg, fieldsToMap(fields))
}

// Error 输出 error 级日志
func (l *Logger) Error(msg string, fields ...Field) {
	l.emit(LevelError, msg, fieldsToMap(fields))
}

// Field 键值对日志字段
type Field struct {
	Key   string
	Value any
}

// F 构造 Field 简写
func F(key string, value any) Field {
	return Field{Key: key, Value: value}
}

func fieldsToMap(fields []Field) map[string]any {
	if len(fields) == 0 {
		return nil
	}
	m := make(map[string]any, len(fields))
	for _, f := range fields {
		m[f.Key] = f.Value
	}
	return m
}
