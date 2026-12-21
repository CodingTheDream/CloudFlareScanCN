package main

import (
	"net"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// blockContains 判断 IP（uint32 表示）是否落在网块内
func blockContains(b ipBlock, u uint32) bool {
	return u >= b.network && u-b.network < (uint32(1)<<(32-b.prefix))
}

// blockInCIDR 判断网块是否整体落在 CIDR 内
func blockInCIDR(b ipBlock, cidr string) bool {
	_, ipnet, err := net.ParseCIDR(cidr)
	if err != nil {
		return false
	}
	ones, _ := ipnet.Mask.Size()
	start := ipToUint32(ipnet.IP)
	return b.network >= start && b.network+(uint32(1)<<(32-b.prefix)) <= start+(uint32(1)<<(32-ones))
}

// makeProbe 构造与 blocks 一一对应的探测结果，classes 指定每个网块的分类
func makeProbe(t *testing.T, blocks []ipBlock, classes ...int) *lineProbe {
	t.Helper()
	if len(classes) != len(blocks) {
		t.Fatalf("分类数 %d 与网块数 %d 不一致", len(classes), len(blocks))
	}
	probe := &lineProbe{blocks: make([]blockProbe, len(blocks))}
	for i, class := range classes {
		bp := &probe.blocks[i]
		switch class {
		case blockClassNearby:
			bp.probes = 3
			bp.reachable = 3
			bp.nearbyHits = 1
			bp.coloSamples = map[string][]float64{"SIN": {50, 51, 52}}
		case blockClassNormal:
			bp.probes = 3
			bp.reachable = 3
			bp.coloSamples = map[string][]float64{"SJC": {150, 151, 152}}
		default:
			// 跳过：探测数 3，可达数 0
			bp.probes = 3
		}
	}
	return probe
}

// TestSplitIPv4Blocks 网块划分：数量、无更大网块、互不重叠、覆盖全部原始网段、顺序一致
func TestSplitIPv4Blocks(t *testing.T) {
	blocks := splitIPv4Blocks()
	if len(blocks) != 382 {
		t.Fatalf("网块数量 = %d, 期望 382", len(blocks))
	}
	for i, b := range blocks {
		if b.prefix < 20 {
			t.Errorf("网块 %d 前缀 = /%d, 不应小于 /20", i, b.prefix)
		}
	}
	// 互不重叠：按网络地址排序后相邻网块不重叠
	sorted := append([]ipBlock(nil), blocks...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].network < sorted[j].network })
	for i := 1; i < len(sorted); i++ {
		prev := sorted[i-1]
		if sorted[i].network < prev.network+(uint32(1)<<(32-prev.prefix)) {
			t.Fatalf("网块重叠: %s/%d 与 %s/%d",
				uint32ToIP(prev.network), prev.prefix, uint32ToIP(sorted[i].network), sorted[i].prefix)
		}
	}
	// 覆盖全部原始网段：网块地址总量与原列表一致（不重叠 + 总量一致 = 恰好覆盖）
	totalAddrs := 0
	for _, b := range blocks {
		totalAddrs += 1 << (32 - b.prefix)
	}
	wantAddrs := 0
	for _, cidr := range cfIPv4CIDRs {
		_, ipnet, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", cidr, err)
		}
		ones, _ := ipnet.Mask.Size()
		wantAddrs += 1 << (32 - ones)
	}
	if totalAddrs != wantAddrs {
		t.Fatalf("网块地址总量 = %d, 期望 %d", totalAddrs, wantAddrs)
	}
	// 顺序与原列表一致：网块所属原始网段的下标序列必须非降
	lastCIDR := -1
	for _, b := range blocks {
		found := -1
		for idx, cidr := range cfIPv4CIDRs {
			if blockInCIDR(b, cidr) {
				found = idx
				break
			}
		}
		if found < 0 {
			t.Fatalf("网块 %s/%d 不在任何原始网段内", uint32ToIP(b.network), b.prefix)
		}
		if found < lastCIDR {
			t.Fatalf("网块顺序与原列表不一致: %s/%d 出现在下标 %d 的网段网块之后",
				uint32ToIP(b.network), b.prefix, lastCIDR)
		}
		lastCIDR = found
	}
}

// TestClassifyBlock 网块分类：跳过 / 邻近 / 普通；限定模式下只分目标与跳过
func TestClassifyBlock(t *testing.T) {
	unrestricted := scanScope{}
	restrictedSIN := scanScope{restricted: true, colos: map[string]bool{"SIN": true}}
	tests := []struct {
		name  string
		bp    blockProbe
		scope scanScope
		want  int
	}{
		{"全不可达跳过", blockProbe{probes: 3}, unrestricted, blockClassSkip},
		{"命中邻近机房为邻近", blockProbe{probes: 3, reachable: 2, nearbyHits: 1,
			coloSamples: map[string][]float64{"SIN": {68}}}, unrestricted, blockClassNearby},
		{"可达但无邻近为普通", blockProbe{probes: 3, reachable: 3,
			coloSamples: map[string][]float64{"SJC": {150, 151, 152}}}, unrestricted, blockClassNormal},
		{"限定模式落在选中机房为目标", blockProbe{probes: 3, reachable: 2,
			coloSamples: map[string][]float64{"SIN": {68}}}, restrictedSIN, blockClassNearby},
		{"限定模式落在其他邻近机房跳过", blockProbe{probes: 3, reachable: 2, nearbyHits: 1,
			coloSamples: map[string][]float64{"NRT": {70}}}, restrictedSIN, blockClassSkip},
		{"限定模式不可达跳过", blockProbe{probes: 3}, restrictedSIN, blockClassSkip},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyBlock(tt.bp, tt.scope); got != tt.want {
				t.Errorf("classifyBlock(%+v, %+v) = %d, 期望 %d", tt.bp, tt.scope, got, tt.want)
			}
		})
	}
}

// makeColoProbe 构造逐网块的机房采样探测结果（不访问网络）：每个元素是网块 → 机房码 → 延迟样本
func makeColoProbe(spec []map[string][]float64) *lineProbe {
	probe := &lineProbe{blocks: make([]blockProbe, len(spec))}
	for i, samples := range spec {
		bp := &probe.blocks[i]
		bp.probes = 3
		bp.reachable = 1
		bp.coloSamples = samples
		for colo := range samples {
			if isNearbyColo(colo) {
				bp.nearbyHits++
			}
		}
	}
	return probe
}

// TestParseColoList 机房名单解析：中英文逗号/分号/空白混排、大小写、去重、空白输入返回空
func TestParseColoList(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"   ", nil},
		{"，；", nil},
		{"NRT", []string{"NRT"}},
		{"nrt, sin", []string{"NRT", "SIN"}},
		{"nrt， sin；hkg; lax", []string{"NRT", "SIN", "HKG", "LAX"}},
		{"nrt sin\thkg\nlax", []string{"NRT", "SIN", "HKG", "LAX"}},
		{"NRT,nrt,NRT , nrt", []string{"NRT"}},
		{"  nrt ，　sin  ", []string{"NRT", "SIN"}}, // 含全角空格
		{"东京", []string{"东京"}},
	}
	for _, tt := range tests {
		if got := parseColoList(tt.in); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("parseColoList(%q) = %v, 期望 %v", tt.in, got, tt.want)
		}
	}
}

// TestResolveScanScope 扫描范围判定：文本名单优先于数字、按中位延迟排序、
// 中位数相同按网块数、N 大于可用数量、没有邻近机房仍为限定、都为空未限定、probe 为 nil 未限定
func TestResolveScanScope(t *testing.T) {
	// SIN 中位延迟低于 NRT；SJC 非邻近机房，不参与
	probe := makeColoProbe([]map[string][]float64{
		{"SIN": {100, 102}}, // 中位 101
		{"NRT": {130, 144}}, // 中位 137
		{"SJC": {50}},
	})

	t.Run("文本名单优先于数字", func(t *testing.T) {
		scope := resolveScanScope(probe, []string{"NRT"}, 2)
		if !scope.restricted || len(scope.colos) != 1 || !scope.colos["NRT"] {
			t.Errorf("应只含文本名单 NRT, 实际 restricted=%v colos=%v", scope.restricted, scope.colos)
		}
	})

	t.Run("按中位延迟从小到大取前 N 个", func(t *testing.T) {
		scope := resolveScanScope(probe, nil, 1)
		if !scope.restricted || len(scope.colos) != 1 || !scope.colos["SIN"] {
			t.Errorf("中位延迟最低的 SIN 应被选中, 实际 restricted=%v colos=%v", scope.restricted, scope.colos)
		}
		scope = resolveScanScope(probe, nil, 2)
		if !scope.restricted || len(scope.colos) != 2 || !scope.colos["SIN"] || !scope.colos["NRT"] {
			t.Errorf("应取前 2 个邻近机房, 实际 restricted=%v colos=%v", scope.restricted, scope.colos)
		}
	})

	t.Run("中位数相同按网块数多的在前", func(t *testing.T) {
		tie := makeColoProbe([]map[string][]float64{
			{"SIN": {100}}, {"SIN": {100}}, // 命中 2 个网块
			{"NRT": {100}}, // 中位数相同，命中 1 个网块
		})
		scope := resolveScanScope(tie, nil, 1)
		if !scope.restricted || len(scope.colos) != 1 || !scope.colos["SIN"] {
			t.Errorf("中位数相同时应选命中网块多的 SIN, 实际 restricted=%v colos=%v", scope.restricted, scope.colos)
		}
	})

	t.Run("N 大于可用数量时有几个取几个", func(t *testing.T) {
		scope := resolveScanScope(probe, nil, 5)
		if !scope.restricted || len(scope.colos) != 2 {
			t.Errorf("只有 2 个邻近机房, 实际 restricted=%v colos=%v", scope.restricted, scope.colos)
		}
	})

	t.Run("没有邻近机房时集合为空但仍为限定", func(t *testing.T) {
		p := makeColoProbe([]map[string][]float64{{"SJC": {50}}})
		scope := resolveScanScope(p, nil, 3)
		if !scope.restricted || len(scope.colos) != 0 {
			t.Errorf("无邻近机房应限定且集合为空, 实际 restricted=%v colos=%v", scope.restricted, scope.colos)
		}
	})

	t.Run("都为空时未限定", func(t *testing.T) {
		if scope := resolveScanScope(probe, nil, 0); scope.restricted {
			t.Errorf("都为空时应未限定, 实际 %+v", scope)
		}
	})

	t.Run("probe 为 nil 未限定", func(t *testing.T) {
		if scope := resolveScanScope(nil, nil, 3); scope.restricted {
			t.Errorf("probe 为 nil 应未限定, 实际 %+v", scope)
		}
	})
}

// TestPlanIPsOrFallback 空计划的兜底判定：仅未限定模式退回全量随机采样，限定模式不做兜底
func TestPlanIPsOrFallback(t *testing.T) {
	t.Run("限定模式空计划不做兜底", func(t *testing.T) {
		scope := scanScope{restricted: true, colos: map[string]bool{"SIN": true}}
		if ips := planIPsOrFallback(nil, scope, 1); len(ips) != 0 {
			t.Errorf("限定模式空计划应不生成任何 IP, 实际 %d 个", len(ips))
		}
	})
	t.Run("未限定模式空计划退回全量随机采样", func(t *testing.T) {
		if ips := planIPsOrFallback(nil, scanScope{}, 1); len(ips) == 0 {
			t.Error("未限定模式空计划应退回全量随机采样")
		}
	})
	t.Run("计划非空按计划生成", func(t *testing.T) {
		b := ipBlock{network: ipToUint32(net.ParseIP("104.16.0.0").To4()), prefix: 20}
		plan := []planBlock{{block: b, count: 10, nearby: true}}
		scope := scanScope{restricted: true, colos: map[string]bool{"SIN": true}}
		if ips := planIPsOrFallback(plan, scope, 1); len(ips) != 10 {
			t.Errorf("计划非空应按计划生成 10 个 IP, 实际 %d 个", len(ips))
		}
	})
}

// TestBuildScanPlan 扫描计划：数量公式、总量上限缩减、兜底空计划、顺序与 IP 落块
func TestBuildScanPlan(t *testing.T) {
	b20 := ipBlock{network: ipToUint32(net.ParseIP("104.16.0.0").To4()), prefix: 20}
	b24 := ipBlock{network: ipToUint32(net.ParseIP("172.64.229.0").To4()), prefix: 24}

	t.Run("数量公式", func(t *testing.T) {
		blocks := []ipBlock{b20, b24}
		probe := makeProbe(t, blocks, blockClassNearby, blockClassNormal)
		plan := buildScanPlan(blocks, probe, 1, scanScope{})
		if len(plan) != 2 {
			t.Fatalf("计划项数 = %d, 期望 2", len(plan))
		}
		// 邻近 /20：max(128, 8×1×16) = 128
		if !plan[0].nearby || plan[0].count != 128 {
			t.Errorf("邻近 /20 网块 count = %d nearby = %v, 期望 128 与 true", plan[0].count, plan[0].nearby)
		}
		// 普通 /24：1×1 = 1
		if plan[1].nearby || plan[1].count != 1 {
			t.Errorf("普通 /24 网块 count = %d nearby = %v, 期望 1 与 false", plan[1].count, plan[1].nearby)
		}
		// 邻近 /20 且 v4Sample=2：8×2×16 = 256
		plan = buildScanPlan(blocks, probe, 2, scanScope{})
		if plan[0].count != 256 {
			t.Errorf("v4Sample=2 时邻近 /20 count = %d, 期望 256", plan[0].count)
		}
	})

	t.Run("邻近小网块全量扫描", func(t *testing.T) {
		blocks := []ipBlock{b24}
		probe := makeProbe(t, blocks, blockClassNearby)
		// /24 的容量是 254，不超过 256：不论采样参数如何都直接全量扫描
		for _, sample := range []int{1, 40} {
			plan := buildScanPlan(blocks, probe, sample, scanScope{})
			if plan[0].count != b24.capacity() {
				t.Errorf("v4Sample=%d 时 /24 邻近网块 count = %d, 期望全量 %d", sample, plan[0].count, b24.capacity())
			}
		}
	})

	t.Run("总量上限按比例缩减", func(t *testing.T) {
		// 10 个邻近 /20，v4Sample=1000：每块 want 封顶 4094，总量 40940 > 20000
		blocks := make([]ipBlock, 10)
		classes := make([]int, 10)
		for i := range blocks {
			blocks[i] = ipBlock{network: b20.network + uint32(i)*4096, prefix: 20}
			classes[i] = blockClassNearby
		}
		probe := makeProbe(t, blocks, classes...)
		plan := buildScanPlan(blocks, probe, 1000, scanScope{})
		total := 0
		for _, pb := range plan {
			if pb.count < 1 {
				t.Errorf("缩减后每个邻近网块至少保留 1 个, 实际 %d", pb.count)
			}
			total += pb.count
		}
		if total > nearbyIPCap {
			t.Errorf("邻近总量 = %d, 超过上限 %d", total, nearbyIPCap)
		}
		// 各网块原始 want 相同，按比例缩减后数量应一致
		for _, pb := range plan {
			if pb.count != plan[0].count {
				t.Errorf("同 want 网块缩减后数量不一致: %d != %d", pb.count, plan[0].count)
			}
		}
	})

	t.Run("全不可达返回空计划", func(t *testing.T) {
		blocks := []ipBlock{b20, b24}
		probe := makeProbe(t, blocks, blockClassSkip, blockClassSkip)
		if plan := buildScanPlan(blocks, probe, 1, scanScope{}); len(plan) != 0 {
			t.Errorf("全不可达时计划应为空, 实际 %d 项", len(plan))
		}
	})

	t.Run("限定模式只含目标网块", func(t *testing.T) {
		blocks := []ipBlock{b20, b24}
		// b20 命中 SIN（目标），b24 可达但只命中 NRT（非目标），应跳过
		probe := &lineProbe{blocks: []blockProbe{
			{probes: 3, reachable: 3, nearbyHits: 1, coloSamples: map[string][]float64{"SIN": {50}}},
			{probes: 3, reachable: 3, nearbyHits: 1, coloSamples: map[string][]float64{"NRT": {60}}},
		}}
		scope := scanScope{restricted: true, colos: map[string]bool{"SIN": true}}
		plan := buildScanPlan(blocks, probe, 1, scope)
		if len(plan) != 1 {
			t.Fatalf("限定模式计划项数 = %d, 期望 1（只含目标网块）", len(plan))
		}
		if !plan[0].nearby || plan[0].count != 128 {
			t.Errorf("目标 /20 网块 count = %d nearby = %v, 期望 128 与 true", plan[0].count, plan[0].nearby)
		}
	})

	t.Run("顺序先邻近后普通且IP落在网块内", func(t *testing.T) {
		b20b := ipBlock{network: b20.network + 4096, prefix: 20}
		b24b := ipBlock{network: b24.network + 256, prefix: 24}
		blocks := []ipBlock{b20, b24, b20b, b24b}
		probe := makeProbe(t, blocks, blockClassNormal, blockClassNearby, blockClassNearby, blockClassNormal)
		plan := buildScanPlan(blocks, probe, 1, scanScope{})
		for i, pb := range plan {
			if want := i < 2; pb.nearby != want {
				t.Errorf("计划顺序错误: 第 %d 项 nearby = %v, 期望 %v", i, pb.nearby, want)
			}
		}
		ips := planIPs(plan)
		wantTotal := 0
		for _, pb := range plan {
			wantTotal += pb.count
		}
		if len(ips) != wantTotal {
			t.Fatalf("生成 IP 数 = %d, 期望 %d", len(ips), wantTotal)
		}
		seen := map[string]bool{}
		for _, ip := range ips {
			if seen[ip] {
				t.Fatalf("IP 重复: %s", ip)
			}
			seen[ip] = true
			u := ipToUint32(net.ParseIP(ip).To4())
			inside := false
			for _, pb := range plan {
				if blockContains(pb.block, u) {
					inside = true
					break
				}
			}
			if !inside {
				t.Fatalf("IP %s 不在任何计划网块内", ip)
			}
		}
	})
}

// TestProbeCache 探测缓存：有效期内命中、过期后未命中、有效期为 0 或负数时不复用
func TestProbeCache(t *testing.T) {
	// 替换时间源并隔离端口缓存，结束后恢复
	origNow := probeNow
	probeCacheMu.Lock()
	origCache := probeCache
	probeCache = map[int]*lineProbe{}
	probeCacheMu.Unlock()
	defer func() {
		probeNow = origNow
		probeCacheMu.Lock()
		probeCache = origCache
		probeCacheMu.Unlock()
	}()

	now := time.Unix(1000000, 0)
	probeNow = func() time.Time { return now }
	ttl := probeCacheTTLFor(10)

	probe := &lineProbe{probedAt: now}
	storeProbe(443, probe)
	if cachedProbe(443, ttl) != probe {
		t.Fatal("有效期内应命中缓存")
	}
	now = now.Add(9 * time.Minute)
	if cachedProbe(443, ttl) != probe {
		t.Fatal("9 分钟后仍应命中缓存")
	}
	// 缓存有效期为 0 或负数（设置填 0）时即使刚探测过也不复用
	if cachedProbe(443, probeCacheTTLFor(0)) != nil {
		t.Fatal("有效期为 0 时不应命中缓存")
	}
	if cachedProbe(443, -time.Minute) != nil {
		t.Fatal("有效期为负数时不应命中缓存")
	}
	now = now.Add(1 * time.Minute) // 恰好达到 10 分钟有效期
	if cachedProbe(443, ttl) != nil {
		t.Fatal("达到有效期后应视为过期")
	}
	if cachedProbe(8443, ttl) != nil {
		t.Fatal("未缓存的端口应未命中")
	}
}

// TestProbeCacheTTLFor 缓存分钟数换算：正常值按分钟，负数按 0，超过上限按上限
func TestProbeCacheTTLFor(t *testing.T) {
	cases := []struct {
		minutes int
		want    time.Duration
	}{
		{0, 0},
		{-5, 0},
		{1, time.Minute},
		{10, 10 * time.Minute},
		{maxProbeCacheMinutes, time.Duration(maxProbeCacheMinutes) * time.Minute},
		{maxProbeCacheMinutes + 1, time.Duration(maxProbeCacheMinutes) * time.Minute},
	}
	for _, tt := range cases {
		if got := probeCacheTTLFor(tt.minutes); got != tt.want {
			t.Errorf("probeCacheTTLFor(%d) = %v, 期望 %v", tt.minutes, got, tt.want)
		}
	}
}

// TestIsNearbyColo 邻近机房判断
// TestStopBeforeRun 扫描开始之前就调用 Stop()：不能被吞掉，
// Run() 应立即结束，且日志如实写明探测被中断。
func TestStopBeforeRun(t *testing.T) {
	probeCacheMu.Lock()
	origCache := probeCache
	probeCache = map[int]*lineProbe{} // 用 8443 端口，避免被其他用例留下的缓存影响
	probeCacheMu.Unlock()
	defer func() {
		probeCacheMu.Lock()
		probeCache = origCache
		probeCacheMu.Unlock()
	}()

	s := NewScanner(4, 8443, 4, 220, 1, 0)
	var logs []string
	s.OnLog = func(msg string) { logs = append(logs, msg) }
	s.Stop()

	start := time.Now()
	if got := s.Run(); len(got) != 0 {
		t.Fatalf("停止后 Run 仍返回了 %d 个结果", len(got))
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("停止后 Run 耗时 %v, 应立即返回", elapsed)
	}

	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "线路探测已中断") {
		t.Errorf("日志应包含「线路探测已中断」, 实际:\n%s", joined)
	}
	for _, msg := range logs {
		if strings.Contains(msg, "线路探测完成") || strings.Contains(msg, "退回全量随机采样") {
			t.Errorf("中断后不应输出误导性的日志: %s", msg)
		}
	}
}

func TestIsNearbyColo(t *testing.T) {
	tests := []struct {
		colo string
		want bool
	}{
		{"HKG", true}, {"MFM", true}, {"TPE", true}, {"KHH", true},
		{"NRT", true}, {"HND", true}, {"KIX", true}, {"NGO", true},
		{"FUK", true}, {"CTS", true}, {"OKA", true}, {"ICN", true},
		{"SIN", true}, {"KUL", true}, {"BKK", true}, {"DMK", true},
		{"MNL", true}, {"SGN", true}, {"HAN", true}, {"CGK", true}, {"DPS", true},
		{"SJC", false}, {"LAX", false}, {"FRA", false},
		{"", false}, {"XXX", false}, {"sin", false},
	}
	for _, tt := range tests {
		if got := isNearbyColo(tt.colo); got != tt.want {
			t.Errorf("isNearbyColo(%q) = %v, 期望 %v", tt.colo, got, tt.want)
		}
	}
}

// TestLiveIPv4Scan 真实线路验证用例：设置环境变量 CFSCAN_LIVE=1 后才运行，
// 用默认参数完整执行一次 IPv4 扫描并打印日志与机房统计，不做硬性断言，只保证不 panic。
func TestLiveIPv4Scan(t *testing.T) {
	if os.Getenv("CFSCAN_LIVE") != "1" {
		t.Skip("设置环境变量 CFSCAN_LIVE=1 后运行真实线路扫描")
	}
	scanner := NewScanner(4, 443, 100, 220, 1, 0)
	scanner.OnLog = func(msg string) {
		t.Log(msg)
	}
	scanner.OnProgress = func(current, total, found int, speed float64) {
		// 进度不打日志，避免刷屏
	}
	scanner.OnResult = func(result ScanResult) {
	}
	results := scanner.Run()
	counts := map[string]int{}
	for _, r := range results {
		counts[r.IataCode]++
	}
	colos := make([]string, 0, len(counts))
	for colo := range counts {
		colos = append(colos, colo)
	}
	sort.Strings(colos)
	t.Logf("结果数: %d", len(results))
	for _, colo := range colos {
		t.Logf("  %s (%s): %d", colo, GetChineseName(colo), counts[colo])
	}
}
