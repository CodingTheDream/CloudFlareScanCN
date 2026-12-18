package main

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// TestHandleScanResultRestrictedScope 限定模式：机房不在所选范围的结果不计入结果列表、
// 不上报页面、不计入已发现，只按机房码记入排除计数
func TestHandleScanResultRestrictedScope(t *testing.T) {
	s := NewScanner(4, 443, 4, 220, 1, 0)
	scope := scanScope{restricted: true, colos: map[string]bool{"HKG": true}}
	var emitted []ScanResult
	s.OnResult = func(result ScanResult) { emitted = append(emitted, result) }

	results := make([]ScanResult, 0)
	found := 0
	handle := s.handleScanResult(&results, &found, scope)
	// 所选机房内 2 个、机房外 3 个（LAX 2 个、SJC 1 个）、失败与超阈值各 1 个
	handle("1.1.1.1", 100, "HKG", nil)
	handle("1.1.1.2", 120, "HKG", nil)
	handle("2.2.2.1", 80, "LAX", nil)
	handle("2.2.2.2", 90, "LAX", nil)
	handle("3.3.3.1", 70, "SJC", nil)
	handle("4.4.4.1", 50, "SJC", errors.New("连接失败")) // 失败既不入结果也不入排除
	handle("5.5.5.1", 999, "HKG", nil)               // 超阈值不入结果

	if len(results) != 2 || found != 2 || len(emitted) != 2 {
		t.Fatalf("只应保留 2 个所选机房内的结果: results=%d found=%d emitted=%d",
			len(results), found, len(emitted))
	}
	for _, r := range results {
		if r.IataCode != "HKG" {
			t.Errorf("结果里混入所选机房之外的机房: %s", r.IataCode)
		}
	}
	want := map[string]int{"LAX": 2, "SJC": 1}
	if !reflect.DeepEqual(s.excludedByColo, want) {
		t.Errorf("排除计数 = %v, 期望 %v", s.excludedByColo, want)
	}
}

// TestHandleScanResultUnrestricted 未限定模式：所有成功度量照旧保留，不产生排除计数
func TestHandleScanResultUnrestricted(t *testing.T) {
	s := NewScanner(4, 443, 4, 220, 1, 0)
	var emitted []ScanResult
	s.OnResult = func(result ScanResult) { emitted = append(emitted, result) }

	results := make([]ScanResult, 0)
	found := 0
	handle := s.handleScanResult(&results, &found, scanScope{})
	handle("1.1.1.1", 100, "HKG", nil)
	handle("2.2.2.1", 80, "LAX", nil)
	handle("3.3.3.1", 70, "SJC", nil)

	if len(results) != 3 || found != 3 || len(emitted) != 3 {
		t.Fatalf("未限定模式应保留全部 3 个结果: results=%d found=%d emitted=%d",
			len(results), found, len(emitted))
	}
	if len(s.excludedByColo) != 0 {
		t.Errorf("未限定模式不应有排除计数, 实际 %v", s.excludedByColo)
	}
}

// TestFormatExcludedResults 收尾日志行：空计数为空串、按数量降序、数量相同按机房码升序
func TestFormatExcludedResults(t *testing.T) {
	if line := formatExcludedResults(nil); line != "" {
		t.Errorf("空计数应返回空串, 实际 %q", line)
	}
	if line := formatExcludedResults(map[string]int{}); line != "" {
		t.Errorf("空计数应返回空串, 实际 %q", line)
	}
	got := formatExcludedResults(map[string]int{"SEA": 6, "LAX": 18, "SJC": 10})
	want := "所选机房之外的 IP 未计入结果：LAX 18 个，SJC 10 个，SEA 6 个，共 34 个"
	if got != want {
		t.Errorf("日志行 = %q, 期望 %q", got, want)
	}
	// 数量相同按机房码升序
	got = formatExcludedResults(map[string]int{"SJC": 1, "HKG": 1})
	want = "所选机房之外的 IP 未计入结果：HKG 1 个，SJC 1 个，共 2 个"
	if got != want {
		t.Errorf("日志行 = %q, 期望 %q", got, want)
	}
}

// TestFormatTopNScopeLine 前 N 个模式的取值说明文案：
// 设置的个数多于命中的邻近机房数时明说，其余情况沿用原文案
func TestFormatTopNScopeLine(t *testing.T) {
	got := formatTopNScopeLine(2, []string{"HKG"})
	want := "设置取前 2 个邻近机房，但线路探测只命中 1 个：HKG (香港)，其余机房跳过"
	if got != want {
		t.Errorf("日志行 = %q, 期望 %q", got, want)
	}
	// 等于命中数时保持原文案
	got = formatTopNScopeLine(2, []string{"HKG", "SIN"})
	want = "按设置取前 2 个: HKG, SIN，其余机房跳过"
	if got != want {
		t.Errorf("日志行 = %q, 期望 %q", got, want)
	}
	// 只命中 1 个且设置就是 1 个时保持原文案（selected 的长度总是 min(topN, 命中数)）
	got = formatTopNScopeLine(1, []string{"HKG"})
	want = "按设置取前 1 个: HKG，其余机房跳过"
	if got != want {
		t.Errorf("日志行 = %q, 期望 %q", got, want)
	}
}

// TestLogScanScopeTopNMoreThanRanked logScanScope 的整体输出：
// 设置个数多于探测命中的邻近机房数时，取值说明行改为明说只命中几个
func TestLogScanScopeTopNMoreThanRanked(t *testing.T) {
	probe := makeColoProbe([]map[string][]float64{
		{"HKG": {50}}, {"SJC": {150}},
	})
	scope := resolveScanScope(probe, nil, 2)
	if !scope.restricted || len(scope.colos) != 1 {
		t.Fatalf("应只选中 HKG, 实际 restricted=%v colos=%v", scope.restricted, scope.colos)
	}
	s := NewScanner(4, 443, 4, 220, 1, 0)
	s.NearbyTopN = 2
	var logs []string
	s.OnLog = func(msg string) { logs = append(logs, msg) }
	s.logScanScope(probe, scope)

	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "设置取前 2 个邻近机房，但线路探测只命中 1 个：HKG (香港)，其余机房跳过") {
		t.Errorf("日志应说明只命中 1 个, 实际:\n%s", joined)
	}
	if strings.Contains(joined, "按设置取前") {
		t.Errorf("命中数不足时不应输出原文案, 实际:\n%s", joined)
	}
}
