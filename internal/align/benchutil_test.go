// benchutil_test.go
// Phase 4 task 27 的 3 个验收用例（task descriptor 要求）：
//  1. P50 计算正确
//  2. P95 计算正确（含线性插值边缘）
//  3. 空 samples 返回 0
//
// 额外覆盖（不属于硬性 3 个用例，作为内部自检）：
//   - P25/P50/P75/P95/P99 一次性返回
//   - 已排序 / 未排序 / 单元素 边界
package align

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestPercentile_P50(t *testing.T) {
	// 偶数个样本（10）：P50 落在 idx=4.5 位置，0-indexed 即 (buf[4]+buf[5])/2
	samples := []time.Duration{
		10 * time.Millisecond,
		20 * time.Millisecond,
		30 * time.Millisecond,
		40 * time.Millisecond,
		50 * time.Millisecond,
		60 * time.Millisecond,
		70 * time.Millisecond,
		80 * time.Millisecond,
		90 * time.Millisecond,
		100 * time.Millisecond,
	}
	got := Percentile(samples, 50)
	// idx = 0.5 * 9 = 4.5；buf[4]=50, buf[5]=60；diff=10；frac=0.5 → 50 + 5 = 55ms
	assert.Equal(t, 55*time.Millisecond, got, "P50 of 10 evenly-spaced samples should be 55ms via linear interp")
}

func TestPercentile_P95(t *testing.T) {
	// 21 个样本 (0..20 step 1ms)：P95 落在 idx=0.95*20=19；buf[19]=19, frac=0
	samples := make([]time.Duration, 21)
	for i := range samples {
		samples[i] = time.Duration(i) * time.Millisecond
	}
	got := Percentile(samples, 95)
	assert.Equal(t, 19*time.Millisecond, got, "P95 of 21 samples 0..20ms should be 19ms exactly")

	// 再验 100 个样本的 P95：idx = 0.95 * 99 = 94.05；buf[94]=94, frac=0.05 → 94 + 0.05 = 94.05ms
	hundred := make([]time.Duration, 100)
	for i := range hundred {
		hundred[i] = time.Duration(i) * time.Millisecond
	}
	got = Percentile(hundred, 95)
	assert.InDelta(t, float64(94*time.Millisecond), float64(got), float64(time.Microsecond*50),
		"P95 of 100 samples 0..99ms should be ~94.05ms")
}

func TestPercentile_EmptySamples(t *testing.T) {
	got := Percentile(nil, 50)
	assert.Equal(t, time.Duration(0), got, "nil slice should return 0")

	got = Percentile([]time.Duration{}, 95)
	assert.Equal(t, time.Duration(0), got, "empty slice should return 0")
}

func TestPercentile_SingleSample(t *testing.T) {
	got := Percentile([]time.Duration{42 * time.Millisecond}, 50)
	assert.Equal(t, 42*time.Millisecond, got)
	got = Percentile([]time.Duration{42 * time.Millisecond}, 99)
	assert.Equal(t, 42*time.Millisecond, got)
}

func TestPercentile_UnsortedInput(t *testing.T) {
	// 输入未排序：内部应自排序后给出正确结果
	unsorted := []time.Duration{
		80 * time.Millisecond,
		10 * time.Millisecond,
		50 * time.Millisecond,
		20 * time.Millisecond,
		100 * time.Millisecond,
		70 * time.Millisecond,
		30 * time.Millisecond,
		40 * time.Millisecond,
		90 * time.Millisecond,
		60 * time.Millisecond,
	}
	got := Percentile(unsorted, 50)
	assert.Equal(t, 55*time.Millisecond, got)
}

func TestPercentile_POutOfRange(t *testing.T) {
	samples := []time.Duration{1 * time.Millisecond, 2 * time.Millisecond, 3 * time.Millisecond}
	// p <= 0 应取最小
	assert.Equal(t, 1*time.Millisecond, Percentile(samples, 0))
	assert.Equal(t, 1*time.Millisecond, Percentile(samples, -10))
	// p >= 100 应取最大
	assert.Equal(t, 3*time.Millisecond, Percentile(samples, 100))
	assert.Equal(t, 3*time.Millisecond, Percentile(samples, 1000))
}

func TestSortDuration(t *testing.T) {
	in := []time.Duration{
		5 * time.Millisecond,
		2 * time.Millisecond,
		8 * time.Millisecond,
		1 * time.Millisecond,
		4 * time.Millisecond,
	}
	SortDuration(in)
	for i := 1; i < len(in); i++ {
		assert.LessOrEqual(t, int64(in[i-1]), int64(in[i]), "sorted slice must be non-decreasing")
	}
}

func TestQuartile_FiveValues(t *testing.T) {
	samples := make([]time.Duration, 100)
	for i := range samples {
		samples[i] = time.Duration(i) * time.Millisecond
	}
	p25, p50, p75, p95, p99 := Quartile(samples)
	// 100 samples: P25=24.75, P50=49.5, P75=74.25, P95=94.05, P99=98.01
	assert.InDelta(t, float64(24750*time.Microsecond), float64(p25), float64(time.Microsecond*50))
	assert.InDelta(t, float64(49500*time.Microsecond), float64(p50), float64(time.Microsecond*50))
	assert.InDelta(t, float64(74250*time.Microsecond), float64(p75), float64(time.Microsecond*50))
	assert.InDelta(t, float64(94050*time.Microsecond), float64(p95), float64(time.Microsecond*50))
	assert.InDelta(t, float64(98010*time.Microsecond), float64(p99), float64(time.Microsecond*50))
}

func TestQuartile_Empty(t *testing.T) {
	p25, p50, p75, p95, p99 := Quartile(nil)
	assert.Equal(t, time.Duration(0), p25)
	assert.Equal(t, time.Duration(0), p50)
	assert.Equal(t, time.Duration(0), p75)
	assert.Equal(t, time.Duration(0), p95)
	assert.Equal(t, time.Duration(0), p99)
}

func TestQuartile_SingleSample(t *testing.T) {
	v := 7 * time.Millisecond
	p25, p50, p75, p95, p99 := Quartile([]time.Duration{v})
	assert.Equal(t, v, p25)
	assert.Equal(t, v, p50)
	assert.Equal(t, v, p75)
	assert.Equal(t, v, p95)
	assert.Equal(t, v, p99)
}
