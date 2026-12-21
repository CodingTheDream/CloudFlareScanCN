package main

import (
	"context"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// nearbyColos 邻近机房集合：对中国大陆线路较友好的亚太机房（IATA 码）
var nearbyColos = map[string]bool{
	"HKG": true, // 香港
	"MFM": true, // 澳门
	"TPE": true, // 台北
	"KHH": true, // 高雄
	"NRT": true, // 东京成田
	"HND": true, // 东京羽田
	"KIX": true, // 大阪
	"NGO": true, // 名古屋
	"FUK": true, // 福冈
	"CTS": true, // 札幌
	"OKA": true, // 冲绳那霸
	"ICN": true, // 首尔
	"SIN": true, // 新加坡
	"KUL": true, // 吉隆坡
	"BKK": true, // 曼谷素万那普
	"DMK": true, // 曼谷廊曼
	"MNL": true, // 马尼拉
	"SGN": true, // 胡志明市
	"HAN": true, // 河内
	"CGK": true, // 雅加达
	"DPS": true, // 巴厘岛登巴萨
}

// isNearbyColo 判断机房码是否属于邻近机房
func isNearbyColo(colo string) bool {
	return nearbyColos[colo]
}

// parseColoList 解析用户输入的机房名单：按逗号（中英文）、分号（中英文）与空白切分，
// 去空白、转大写、去空串，去重并保持首次出现顺序。不校验是否为邻近机房。
func parseColoList(s string) []string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || unicode.IsSpace(r)
	})
	seen := make(map[string]bool, len(fields))
	var colos []string
	for _, field := range fields {
		colo := strings.ToUpper(strings.TrimSpace(field))
		if colo == "" || seen[colo] {
			continue
		}
		seen[colo] = true
		colos = append(colos, colo)
	}
	return colos
}

// probeIPsPerBlock 每个网块的探测 IP 数
const probeIPsPerBlock = 3

// 线路探测缓存分钟数的默认值、上限与默认有效期（在设置面板里可调，0 表示每次扫描都重新探测）
const (
	defaultProbeCacheMinutes = 10
	maxProbeCacheMinutes     = 1440
)

// probeCacheTTLFor 把设置里的缓存分钟数换算成有效期：小于 0 按 0，超过上限按上限
func probeCacheTTLFor(minutes int) time.Duration {
	if minutes < 0 {
		minutes = 0
	}
	if minutes > maxProbeCacheMinutes {
		minutes = maxProbeCacheMinutes
	}
	return time.Duration(minutes) * time.Minute
}

// 线路探测缓存（按端口区分），互斥锁保护；probeNow 时间源可替换以便单测
var (
	probeCacheMu sync.Mutex
	probeCache   = map[int]*lineProbe{}
	probeNow     = time.Now
)

// blockProbe 单个网块的探测统计
type blockProbe struct {
	probes      int                  // 探测数
	reachable   int                  // 可达数
	nearbyHits  int                  // 命中邻近机房的探测数
	coloSamples map[string][]float64 // 机房码 → 该机房探测的延迟样本（毫秒）
}

// lineProbe 一次线路探测的结果，blocks 与 splitIPv4Blocks 的网块列表一一对应
type lineProbe struct {
	blocks   []blockProbe // 逐网块统计
	probedAt time.Time    // 探测完成时间
}

// 网块分类
const (
	blockClassSkip   = 0 // 跳过：可达数为 0；限定模式下还包括未落在选中机房的可达网块
	blockClassNearby = 1 // 命中邻近机房（限定模式下表示目标网块）
	blockClassNormal = 2 // 可达但未命中邻近机房（仅未限定模式）
)

// scanScope 扫描范围：restricted 表示限定模式（只扫 colos 内的机房），否则未限定
type scanScope struct {
	restricted bool
	colos      map[string]bool
}

// coloStat 邻近机房的探测统计
type coloStat struct {
	colo   string  // 机房码
	median float64 // 全部延迟样本的中位数（毫秒）
	blocks int     // 命中的网块数
}

// rankedNearbyColos 汇总探测结果里的邻近机房并排序（纯函数）：
// 按全部延迟样本的中位数从小到大，中位数相同则命中的网块数多的在前，再按机房码升序。
func rankedNearbyColos(probe *lineProbe) []coloStat {
	samples := map[string][]float64{}
	blocks := map[string]int{}
	for _, bp := range probe.blocks {
		for colo, s := range bp.coloSamples {
			if !isNearbyColo(colo) {
				continue
			}
			samples[colo] = append(samples[colo], s...)
			blocks[colo]++
		}
	}
	stats := make([]coloStat, 0, len(samples))
	for colo, s := range samples {
		stats = append(stats, coloStat{colo: colo, median: median(s), blocks: blocks[colo]})
	}
	sort.Slice(stats, func(i, j int) bool {
		if stats[i].median != stats[j].median {
			return stats[i].median < stats[j].median
		}
		if stats[i].blocks != stats[j].blocks {
			return stats[i].blocks > stats[j].blocks
		}
		return stats[i].colo < stats[j].colo
	})
	return stats
}

// resolveScanScope 计算本次扫描的范围（纯函数）：文本名单优先，其次按中位延迟取
// 探测到的邻近机房中前 topN 个，都为空则不限定；probe 为 nil 按未限定处理。
func resolveScanScope(probe *lineProbe, target []string, topN int) scanScope {
	if len(target) > 0 {
		colos := make(map[string]bool, len(target))
		for _, colo := range target {
			colos[colo] = true
		}
		return scanScope{restricted: true, colos: colos}
	}
	if topN > 0 && probe != nil {
		ranked := rankedNearbyColos(probe)
		if topN < len(ranked) {
			ranked = ranked[:topN]
		}
		colos := make(map[string]bool, len(ranked))
		for _, st := range ranked {
			colos[st.colo] = true
		}
		return scanScope{restricted: true, colos: colos}
	}
	return scanScope{}
}

// classifyBlock 按探测统计与扫描范围分类网块：
// 不可达一律跳过；限定模式下探测样本出现任一选中机房的是目标网块，其余可达网块跳过；
// 未限定模式按命中邻近机房与否分为邻近/普通。
func classifyBlock(bp blockProbe, scope scanScope) int {
	if bp.reachable == 0 {
		return blockClassSkip
	}
	if scope.restricted {
		for colo := range bp.coloSamples {
			if scope.colos[colo] {
				return blockClassNearby // 目标网块
			}
		}
		return blockClassSkip
	}
	if bp.nearbyHits >= 1 {
		return blockClassNearby
	}
	return blockClassNormal
}

// nearbyBlockMinIPs 邻近网块的最低采样 IP 数
const nearbyBlockMinIPs = 128

// nearbySampleFactor 邻近网块按 /24 数量的采样倍数
const nearbySampleFactor = 8

// nearbyIPCap 所有邻近网块的 IP 总量上限
const nearbyIPCap = 20000

// smallNearbyBlockFullScan 容量不超过一个 /24 的邻近网块直接全量扫描（只有 254 个地址，代价很小）
const smallNearbyBlockFullScan = 256

// planBlock 扫描计划中的一项
type planBlock struct {
	block  ipBlock // 网块
	count  int     // 计划采样的 IP 数
	nearby bool    // 是否邻近网块
}

// buildScanPlan 依据探测结果、采样参数与扫描范围生成扫描计划（纯函数）：
// 邻近网块（限定模式下即目标网块）取 max(128, 8×v4Sample×/24数) 且不超过网块容量，
// 其中容量不超过一个 /24 的小网块全量扫描，普通网块取 v4Sample×/24数（限定模式没有普通网块）；
// 邻近总量不超过 nearbyIPCap，超出时按比例缩减且每个网块至少保留 1 个；
// 邻近网块排在前面，同类内部打乱顺序。
func buildScanPlan(blocks []ipBlock, probe *lineProbe, v4Sample int, scope scanScope) []planBlock {
	if v4Sample < 1 {
		v4Sample = 1
	}
	var nearbyList, normalList []planBlock
	nearbyTotal := 0
	for i, block := range blocks {
		switch classifyBlock(probe.blocks[i], scope) {
		case blockClassSkip:
			continue // 跳过的网块不生成任何 IP
		case blockClassNearby:
			want := nearbySampleFactor * v4Sample * block.slash24Count()
			if want < nearbyBlockMinIPs {
				want = nearbyBlockMinIPs
			}
			if capIPs := block.capacity(); capIPs <= smallNearbyBlockFullScan || want > capIPs {
				want = capIPs // 小网块全量扫描，其余不超过网块容量
			}
			nearbyList = append(nearbyList, planBlock{block: block, count: want, nearby: true})
			nearbyTotal += want
		default:
			want := v4Sample * block.slash24Count()
			if capIPs := block.capacity(); want > capIPs {
				want = capIPs
			}
			normalList = append(normalList, planBlock{block: block, count: want})
		}
	}
	// 邻近总量超上限时按比例缩减，每个网块至少保留 1 个
	if nearbyTotal > nearbyIPCap {
		for i := range nearbyList {
			scaled := nearbyList[i].count * nearbyIPCap / nearbyTotal
			if scaled < 1 {
				scaled = 1
			}
			nearbyList[i].count = scaled
		}
	}
	// 同类内部打乱顺序（用户提前停止时，邻近结果已经先拿到）
	rand.Shuffle(len(nearbyList), func(i, j int) { nearbyList[i], nearbyList[j] = nearbyList[j], nearbyList[i] })
	rand.Shuffle(len(normalList), func(i, j int) { normalList[i], normalList[j] = normalList[j], normalList[i] })
	return append(nearbyList, normalList...)
}

// planIPs 按扫描计划生成 IP 列表（纯函数）：沿用计划顺序，块内随机取样互不重复
func planIPs(plan []planBlock) []string {
	var ips []string
	for _, pb := range plan {
		ips = append(ips, randomIPsInBlock(pb.block, pb.count)...)
	}
	return ips
}

// planIPsOrFallback 依据扫描计划生成待测 IP 列表（含空计划兜底判定）：
// 计划非空按计划生成；计划为空时仅未限定模式退回全量随机采样兜底，
// 限定模式没有目标网块时不做兜底，返回空列表（本次不扫描）。
func planIPsOrFallback(plan []planBlock, scope scanScope, sample int) []string {
	if len(plan) == 0 {
		if scope.restricted {
			return nil
		}
		return generateIPv4List(sample)
	}
	return planIPs(plan)
}

// cachedProbe 取端口对应的探测缓存，ttl <= 0（不复用缓存）、未命中或已过期返回 nil
func cachedProbe(port int, ttl time.Duration) *lineProbe {
	if ttl <= 0 {
		return nil
	}
	probeCacheMu.Lock()
	defer probeCacheMu.Unlock()
	probe, ok := probeCache[port]
	if !ok {
		return nil
	}
	if probeNow().Sub(probe.probedAt) >= ttl {
		return nil // 已过期，需要重新探测
	}
	return probe
}

// storeProbe 写入端口的探测缓存
func storeProbe(port int, probe *lineProbe) {
	probeCacheMu.Lock()
	defer probeCacheMu.Unlock()
	probeCache[port] = probe
}

// runLineProbe 对所有网块做线路探测（每个网块随机取 3 个 IP），返回逐网块统计。
// 探测被停止时立即结束并如实记录日志，不写入缓存。
func (s *Scanner) runLineProbe(ctx context.Context, blocks []ipBlock) *lineProbe {
	s.log(fmt.Sprintf("正在进行线路探测: %d 个网块 × %d 个 IP (端口: %d)...", len(blocks), probeIPsPerBlock, s.Port))

	probe := &lineProbe{blocks: make([]blockProbe, len(blocks))}
	// 探测 IP → 网块下标（各网块地址范围互不重叠，IP 不会重复）
	ipToBlock := make(map[string]int)
	probeTargets := make([]string, 0, len(blocks)*probeIPsPerBlock)
	for i, block := range blocks {
		for _, ip := range randomIPsInBlock(block, probeIPsPerBlock) {
			ipToBlock[ip] = i
			probeTargets = append(probeTargets, ip)
		}
	}

	var probeFound int // 探测阶段不产生扫描结果，进度里的 found 保持 0
	start := time.Now()
	s.runMeasurePool(ctx, probeTargets, len(probeTargets), &probeFound, func(ip string, latency float64, iata string, err error) {
		bp := &probe.blocks[ipToBlock[ip]]
		bp.probes++
		if err != nil {
			return
		}
		bp.reachable++
		if bp.coloSamples == nil {
			bp.coloSamples = make(map[string][]float64)
		}
		bp.coloSamples[iata] = append(bp.coloSamples[iata], latency)
		if isNearbyColo(iata) {
			bp.nearbyHits++
		}
	})
	// 探测被停止：不写缓存（避免残缺结果占用整个有效期），也不输出误导性的探测摘要
	if ctx.Err() != nil {
		s.log("线路探测已中断")
		return probe
	}
	probe.probedAt = probeNow()
	storeProbe(s.Port, probe)
	s.logProbeSummary(probe, time.Since(start))
	return probe
}

// logProbeSummary 输出探测结果摘要：邻近机房按网块数降序，其余机房合并成一行
func (s *Scanner) logProbeSummary(probe *lineProbe, elapsed time.Duration) {
	reachable := 0
	skipped := 0
	nearbyBlocks := 0
	nearbyBlockCount := map[string]int{}    // 邻近机房 → 命中的网块数
	nearbySamples := map[string][]float64{} // 邻近机房 → 全部延迟样本
	otherBlockCount := map[string]int{}     // 其他机房 → 命中的网块数
	for _, bp := range probe.blocks {
		if bp.reachable == 0 {
			skipped++
			continue
		}
		reachable++
		hitNearby := false
		for colo, samples := range bp.coloSamples {
			if isNearbyColo(colo) {
				hitNearby = true
				nearbyBlockCount[colo]++
				nearbySamples[colo] = append(nearbySamples[colo], samples...)
			} else {
				otherBlockCount[colo]++
			}
		}
		if hitNearby {
			nearbyBlocks++
		}
	}

	s.log(fmt.Sprintf("线路探测完成, 耗时 %.1f 秒: 可达网块 %d/%d, 其中命中邻近机房 %d 个",
		elapsed.Seconds(), reachable, len(probe.blocks), nearbyBlocks))

	// 邻近机房逐行列出（按网块数降序）
	for _, colo := range sortColosByCount(nearbyBlockCount) {
		s.log(fmt.Sprintf("  %s (%s): %d 个网块, 中位延迟 %.0f ms",
			colo, GetChineseName(colo), nearbyBlockCount[colo], median(nearbySamples[colo])))
	}
	// 其余机房合并成一行
	if others := sortColosByCount(otherBlockCount); len(others) > 0 {
		parts := make([]string, 0, len(others))
		for _, colo := range others {
			parts = append(parts, fmt.Sprintf("%s %d 个网块", colo, otherBlockCount[colo]))
		}
		s.log("  其他机房: " + strings.Join(parts, ", "))
	}
	if skipped > 0 {
		s.log(fmt.Sprintf("跳过 %d 个不可达网块", skipped))
	}
}

// formatColoNames 机房列表输出为 "码 (中文名)" 格式，逗号分隔
func formatColoNames(colos []string) string {
	parts := make([]string, 0, len(colos))
	for _, colo := range colos {
		parts = append(parts, fmt.Sprintf("%s (%s)", colo, GetChineseName(colo)))
	}
	return strings.Join(parts, ", ")
}

// formatTopNScopeLine 前 N 个模式的取值说明文案（selected 为实际选中的机房列表）：
// 设置的个数多于探测到的邻近机房数时明说只命中了几个，其余情况沿用原文案
func formatTopNScopeLine(topN int, selected []string) string {
	if topN > len(selected) {
		return fmt.Sprintf("设置取前 %d 个邻近机房，但线路探测只命中 %d 个：%s，其余机房跳过",
			topN, len(selected), formatColoNames(selected))
	}
	return fmt.Sprintf("按设置取前 %d 个: %s，其余机房跳过", topN, strings.Join(selected, ", "))
}

// logScanScope 限定模式在扫描前输出范围说明日志（调用方已保证 scope.restricted）
func (s *Scanner) logScanScope(probe *lineProbe, scope scanScope) {
	if len(s.TargetColos) > 0 {
		// 文本名单模式：按用户填写的机房扫描
		s.log(fmt.Sprintf("按设置只扫描: %s，其余机房跳过", formatColoNames(s.TargetColos)))
		return
	}
	// 前 N 个模式：先列出探测到的邻近机房延迟排名，再说明取前几个
	ranked := rankedNearbyColos(probe)
	if len(ranked) == 0 {
		s.log("没有探测到邻近机房")
		return
	}
	parts := make([]string, 0, len(ranked))
	for _, st := range ranked {
		parts = append(parts, fmt.Sprintf("%s (%s) %.0f ms, %d 个网块",
			st.colo, GetChineseName(st.colo), st.median, st.blocks))
	}
	s.log("邻近机房延迟排名: " + strings.Join(parts, "; "))
	n := s.NearbyTopN
	if n > len(ranked) {
		n = len(ranked)
	}
	selected := make([]string, 0, n)
	for _, st := range ranked[:n] {
		selected = append(selected, st.colo)
	}
	s.log(formatTopNScopeLine(s.NearbyTopN, selected))
}

// orderedScopeColos 限定模式选中的机房列表（按名单顺序或延迟排名顺序），用于日志输出
func (s *Scanner) orderedScopeColos(probe *lineProbe, scope scanScope) []string {
	if len(s.TargetColos) > 0 {
		return s.TargetColos
	}
	var ordered []string
	for _, st := range rankedNearbyColos(probe) {
		if scope.colos[st.colo] {
			ordered = append(ordered, st.colo)
		}
	}
	return ordered
}

// logPlan 输出扫描计划：限定模式下只有目标网块，并写明按设置跳过的其他可达网块数；
// 未限定模式按邻近/普通网块输出，与原有措辞一致。
func (s *Scanner) logPlan(plan []planBlock, scope scanScope, probe *lineProbe) {
	nearbyBlocks, nearbyIPs, normalBlocks, normalIPs := 0, 0, 0, 0
	for _, pb := range plan {
		if pb.nearby {
			nearbyBlocks++
			nearbyIPs += pb.count
		} else {
			normalBlocks++
			normalIPs += pb.count
		}
	}
	if scope.restricted {
		skipped := 0
		for _, bp := range probe.blocks {
			if bp.reachable > 0 && classifyBlock(bp, scope) == blockClassSkip {
				skipped++
			}
		}
		s.log(fmt.Sprintf("扫描计划: 目标网块 %d 个 → %d 个 IP；按设置跳过其他可达网块 %d 个",
			nearbyBlocks, nearbyIPs, skipped))
		return
	}
	s.log(fmt.Sprintf("扫描计划: 邻近网块 %d 个 → %d 个 IP; 普通网块 %d 个 → %d 个 IP",
		nearbyBlocks, nearbyIPs, normalBlocks, normalIPs))
}

// logNearbyResults 扫描结束后按结果数降序输出各机房的结果数与中位延迟：
// 限定模式只汇总选中机房，未限定模式只汇总邻近机房。
func (s *Scanner) logNearbyResults(results []ScanResult, scope scanScope) {
	resultCount := map[string]int{}
	resultSamples := map[string][]float64{}
	for _, r := range results {
		if scope.restricted {
			if !scope.colos[r.IataCode] {
				continue
			}
		} else if !isNearbyColo(r.IataCode) {
			continue
		}
		resultCount[r.IataCode]++
		resultSamples[r.IataCode] = append(resultSamples[r.IataCode], r.LatencyMs)
	}
	for _, colo := range sortColosByCount(resultCount) {
		s.log(fmt.Sprintf("  %s (%s): %d 个结果, 中位延迟 %.0f ms",
			colo, GetChineseName(colo), resultCount[colo], median(resultSamples[colo])))
	}
}

// sortColosByCount 机房码按计数降序排列，数量相同时按机房码升序（保证输出稳定）
func sortColosByCount(counts map[string]int) []string {
	colos := make([]string, 0, len(counts))
	for colo := range counts {
		colos = append(colos, colo)
	}
	sort.Slice(colos, func(i, j int) bool {
		if counts[colos[i]] != counts[colos[j]] {
			return counts[colos[i]] > counts[colos[j]]
		}
		return colos[i] < colos[j]
	})
	return colos
}

// median 样本中位数（偶数个取中间两个的平均值），空样本返回 0
func median(samples []float64) float64 {
	if len(samples) == 0 {
		return 0
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	if len(sorted)%2 == 1 {
		return sorted[len(sorted)/2]
	}
	return (sorted[len(sorted)/2-1] + sorted[len(sorted)/2]) / 2
}
