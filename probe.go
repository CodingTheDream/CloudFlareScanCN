package main

import (
	"context"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"time"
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

// probeIPsPerBlock 每个网块的探测 IP 数
const probeIPsPerBlock = 3

// probeCacheTTL 线路探测缓存有效期
const probeCacheTTL = 10 * time.Minute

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
	blockClassSkip   = 0 // 可达数为 0，跳过
	blockClassNearby = 1 // 命中邻近机房
	blockClassNormal = 2 // 可达但未命中邻近机房
)

// classifyBlock 按探测统计分类网块
func classifyBlock(bp blockProbe) int {
	if bp.reachable == 0 {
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

// buildScanPlan 依据探测结果与采样参数生成扫描计划（纯函数）：
// 邻近网块取 max(128, 8×v4Sample×/24数) 且不超过网块容量，其中容量不超过一个 /24 的小网块全量扫描，
// 普通网块取 v4Sample×/24数；
// 邻近总量不超过 nearbyIPCap，超出时按比例缩减且每个网块至少保留 1 个；
// 邻近网块排在前面，同类内部打乱顺序。
func buildScanPlan(blocks []ipBlock, probe *lineProbe, v4Sample int) []planBlock {
	if v4Sample < 1 {
		v4Sample = 1
	}
	var nearbyList, normalList []planBlock
	nearbyTotal := 0
	for i, block := range blocks {
		switch classifyBlock(probe.blocks[i]) {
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

// cachedProbe 取端口对应的探测缓存，未命中或已过期返回 nil
func cachedProbe(port int) *lineProbe {
	probeCacheMu.Lock()
	defer probeCacheMu.Unlock()
	probe, ok := probeCache[port]
	if !ok {
		return nil
	}
	if probeNow().Sub(probe.probedAt) >= probeCacheTTL {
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

// logPlan 输出扫描计划
func (s *Scanner) logPlan(plan []planBlock) {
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
	s.log(fmt.Sprintf("扫描计划: 邻近网块 %d 个 → %d 个 IP; 普通网块 %d 个 → %d 个 IP",
		nearbyBlocks, nearbyIPs, normalBlocks, normalIPs))
}

// logNearbyResults 扫描结束后按数量降序输出各邻近机房的结果数与中位延迟
func (s *Scanner) logNearbyResults(results []ScanResult) {
	resultCount := map[string]int{}
	resultSamples := map[string][]float64{}
	for _, r := range results {
		if !isNearbyColo(r.IataCode) {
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
