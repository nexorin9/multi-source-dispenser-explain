// benchutil.go
// 提供 benchmark 报告生成所需的 percentile / quartile 计算辅助。
// Phase 4 task 27 (M2 deep-dive M)：用于 task 29 与 demo.sh 场景 E
// 的 1000-sample benchmark 报告生成；也可被任何对齐模块复用。
package align

import (
	"errors"
	"sort"
	"time"
)

// SortDuration 对一段 time.Duration 切片做升序排序（in-place）。
// 对百分位/四分位计算须先调用一次。
//
// 排序策略：直接复用标准库的 sort.Sort；便于 Percentile / Quartile
// 多次复用同一有序切片而无副作用。
func SortDuration(samples []time.Duration) {
	sort.Slice(samples, func(i, j int) bool {
		return samples[i] < samples[j]
	})
}

// Percentile 计算给定样本切片上的 p 分位（0 < p <= 100）。
// 期望输入已经过 SortDuration 排序；但为安全起见，内部会先拷贝
// 并就地排序，避免污染调用方数据。
//
// 使用线性插值（与 numpy 默认 "linear" 一致）：
//
//	idx = (p / 100) * (n - 1)；取 floor/ceil 两个相邻样本线性插值。
//
// 边界：
//   - 空切片返回 0（不 panic）；
//   - 单元素切片直接返回该值（任意 p）；
//   - p <= 0 视为 p=0；p > 100 视为 p=100；
//   - nil 安全。
func Percentile(samples []time.Duration, p float64) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	if len(samples) == 1 {
		return samples[0]
	}
	// 拷贝一份，避免对调用方已排序的数据二次排序引入不一致
	buf := make([]time.Duration, len(samples))
	copy(buf, samples)
	SortDuration(buf)

	if p <= 0 {
		return buf[0]
	}
	if p >= 100 {
		return buf[len(buf)-1]
	}

	pos := (p / 100.0) * float64(len(buf)-1)
	lo := int(pos)
	frac := pos - float64(lo)
	if lo+1 >= len(buf) {
		return buf[lo]
	}
	diff := buf[lo+1] - buf[lo]
	return buf[lo] + time.Duration(float64(diff)*frac)
}

// Quartile 返回 P25 / P50 / P75 / P95 / P99 共 5 个常用分位。
// 期望输入已排序；内部同样会先拷贝再排序，避免污染调用方。
// 空切片返回全部 0；单元素切片每个分位都等于该元素。
func Quartile(samples []time.Duration) (p25, p50, p75, p95, p99 time.Duration) {
	if len(samples) == 0 {
		return
	}
	p25 = Percentile(samples, 25)
	p50 = Percentile(samples, 50)
	p75 = Percentile(samples, 75)
	p95 = Percentile(samples, 95)
	p99 = Percentile(samples, 99)
	return
}

// ErrEmptySamples 在调用方硬要求「不允许空输入」时返回。
// 当前 Percentile / Quartile 直接对空输入返回零值；该错误
// 保留给后续可能加入的严格校验。
var ErrEmptySamples = errors.New("align: empty samples")
