package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

type ScanResult struct {
	IP          string  `json:"ip"`
	Port        int     `json:"port"`
	LatencyMs   float64 `json:"latencyMs"`
	IataCode    string  `json:"iataCode"`
	ChineseName string  `json:"chineseName"`
	Success     bool    `json:"success"`
}

type Scanner struct {
	Version          int
	Port             int
	MaxWorkers       int
	LatencyThreshold int
	V4Sample         int
	V6Sample         int

	// TargetColos 只扫描这些机房（IATA 码）；为空表示不按名单限制
	TargetColos []string
	// NearbyTopN TargetColos 为空且大于 0 时，只扫探测到的邻近机房中延迟最低的前 N 个
	NearbyTopN int
	// ProbeCacheTTL 线路探测缓存有效期；<= 0 表示不复用缓存，每次扫描都重新探测
	ProbeCacheTTL time.Duration

	OnLog      func(msg string)
	OnProgress func(current, total, found int, speed float64)
	OnResult   func(result ScanResult)

	// excludedByColo 限定模式下被排除的结果计数（机房码 → 个数）：
	// 只在度量池锁内写入，池结束后读取，因此无需额外的锁
	excludedByColo map[string]int

	// context 与取消函数在构造时就创建：扫描开始前调用 Stop() 也不会被吞掉
	ctx    context.Context
	cancel context.CancelFunc
}

// NewScanner 接收6个参数
func NewScanner(version, port, maxWorkers, latencyThreshold, v4Sample, v6Sample int) *Scanner {
	ctx, cancel := context.WithCancel(context.Background())
	return &Scanner{
		Version:          version,
		Port:             port,
		MaxWorkers:       maxWorkers,
		LatencyThreshold: latencyThreshold,
		V4Sample:         v4Sample,
		V6Sample:         v6Sample,
		ProbeCacheTTL:    probeCacheTTLFor(defaultProbeCacheMinutes),
		ctx:              ctx,
		cancel:           cancel,
	}
}

// Stop 取消扫描 context：不再开始新的 IP，进行中的连接尽快中断
func (s *Scanner) Stop() {
	s.cancel()
}

// progressInterval 进度上报的最小间隔（节流）
const progressInterval = 200 * time.Millisecond

func (s *Scanner) Run() []ScanResult {
	defer s.cancel() // 结束后释放 context 资源
	ctx := s.ctx

	// 度量只走 TLS，选到 Cloudflare 的明文端口时提前说明，避免用户以为扫描出了问题
	if !isTLSPort(s.Port) {
		s.log(fmt.Sprintf("提示: 端口 %d 不是 Cloudflare 的 HTTPS 端口, 度量依赖 TLS, 可能扫不到结果", s.Port))
	}

	results := make([]ScanResult, 0)
	found := 0

	var scope scanScope
	if s.Version == 4 {
		// IPv4 两阶段：先线路探测（或读缓存），再按扫描计划执行
		scope = s.runIPv4(ctx, &results, &found)
	} else {
		if len(s.TargetColos) > 0 || s.NearbyTopN > 0 {
			s.log("IPv6 扫描暂不支持只扫指定机房, 按原方式扫描")
		}
		// IPv6 保持原有单阶段流程
		s.log(fmt.Sprintf("正在从Cloudflare IPv%d IP段生成随机IP... (端口: %d)", s.Version, s.Port))
		ips := generateIPv6List(s.V6Sample)
		if len(ips) == 0 {
			s.log(fmt.Sprintf("错误: 未能生成IPv%d IP列表", s.Version))
			return nil
		}
		s.log(fmt.Sprintf("已生成 %d 个随机IPv%d IP", len(ips), s.Version))
		s.log(fmt.Sprintf("开始延迟测试 %d 个IPv%d IP...", len(ips), s.Version))
		s.runMeasurePool(ctx, ips, len(ips), &found, s.handleScanResult(&results, &found, scanScope{}))
	}

	s.log(fmt.Sprintf("扫描结束，共发现 %d 个可用IP", len(results)))
	if s.Version == 4 {
		// 限定模式下说明所选机房之外的结果为何没计入，放在地区统计之前
		if line := formatExcludedResults(s.excludedByColo); line != "" {
			s.log(line)
		}
		s.logNearbyResults(results, scope)
	}
	return results
}

// runIPv4 IPv4 两阶段扫描：先线路探测（或读缓存），再按扫描计划执行，
// 返回本次扫描采用的扫描范围（限定范围在取出探测结果之后再计算，改设置无需重新探测）
func (s *Scanner) runIPv4(ctx context.Context, results *[]ScanResult, found *int) scanScope {
	sample := s.V4Sample
	if sample < 1 {
		sample = 1 // v4Sample ≤ 0 按 1 处理
	}

	// 阶段一：线路探测（缓存有效期内直接复用；有效期为 0 时每次都重新探测）
	blocks := splitIPv4Blocks()
	probe := cachedProbe(s.Port, s.ProbeCacheTTL)
	if probe != nil {
		s.log(fmt.Sprintf("线路探测缓存命中 (端口: %d, %.0f 分钟前探测), 直接复用探测结果",
			s.Port, probeNow().Sub(probe.probedAt).Minutes()))
	} else {
		probe = s.runLineProbe(ctx, blocks)
		if ctx.Err() != nil {
			return scanScope{} // 探测阶段被停止：不再生成扫描计划
		}
	}

	// 阶段二：按扫描计划生成 IP 并度量
	scope := resolveScanScope(probe, s.TargetColos, s.NearbyTopN)
	if scope.restricted {
		s.logScanScope(probe, scope)
	}
	plan := buildScanPlan(blocks, probe, sample, scope)
	if len(plan) == 0 {
		if scope.restricted {
			// 限定模式没有目标网块：不做兜底的全量随机采样，直接结束
			if len(scope.colos) > 0 {
				s.log(fmt.Sprintf("没有落到 %s 的可达网块, 本次不扫描",
					formatColoNames(s.orderedScopeColos(probe, scope))))
			}
			return scope
		}
		// 兜底：没有任何可达网块时退回原来的全量随机采样（仅未限定模式）
		s.log("没有可达网块, 退回全量随机采样模式")
	}
	ips := planIPsOrFallback(plan, scope, sample)
	s.log(fmt.Sprintf("开始延迟测试 %d 个IPv4 IP...", len(ips)))
	s.runMeasurePool(ctx, ips, len(ips), found, s.handleScanResult(results, found, scope))
	return scope
}

// runMeasurePool 固定 worker 池（探测与扫描两阶段共用）：
// 对 ips 逐个执行 measureIP，每完成一个在锁内调用 handle，
// 进度按 progressInterval 节流上报，阶段结束时上报最终值。
func (s *Scanner) runMeasurePool(ctx context.Context, ips []string, total int, found *int, handle func(ip string, latency float64, iata string, err error)) {
	workers := s.MaxWorkers
	if workers < 1 {
		workers = 1
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	completed := 0
	var lastEmit time.Time // 上次进度上报时间（零值让首个进度立即上报）
	startTime := time.Now()

	// 固定 worker 池 + 任务 channel，不再每个 IP 起一个 goroutine
	tasks := make(chan string)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ip := range tasks {
				latency, iata, err := measureIP(ctx, ip, s.Port)
				mu.Lock()
				completed++
				handle(ip, latency, iata, err)
				// 进度节流：距上次上报不足 200ms 就跳过，阶段结束再补最终值
				if now := time.Now(); now.Sub(lastEmit) >= progressInterval {
					lastEmit = now
					s.emitProgress(completed, total, *found, startTime)
				}
				mu.Unlock()
			}
		}()
	}

	// 生产端逐个投递任务；停止后不再投递新的 IP，
	// worker 会快速清空 channel（已取消的 context 会让度量立即失败）
	for _, ip := range ips {
		if ctx.Err() != nil {
			break
		}
		tasks <- ip
	}
	close(tasks)
	wg.Wait()

	// 阶段结束必须上报最终进度
	mu.Lock()
	s.emitProgress(completed, total, *found, startTime)
	mu.Unlock()
}

// handleScanResult 扫描阶段的度量回调（在池锁内调用）：
// 度量失败视为不可达，延迟超上限的不保留；
// 限定模式下机房不在所选范围内的结果不计入结果列表、不上报页面、不计入已发现，
// 只按机房码记入排除计数（如选了香港时少数 IP 被路由到 LAX/SJC/SEA）
func (s *Scanner) handleScanResult(results *[]ScanResult, found *int, scope scanScope) func(ip string, latency float64, iata string, err error) {
	return func(ip string, latency float64, iata string, err error) {
		if err != nil || latency > float64(s.LatencyThreshold) {
			return
		}
		if scope.restricted && !scope.colos[iata] {
			if s.excludedByColo == nil {
				s.excludedByColo = make(map[string]int)
			}
			s.excludedByColo[iata]++
			return
		}
		result := ScanResult{
			IP:          ip,
			Port:        s.Port,
			LatencyMs:   latency,
			IataCode:    iata,
			ChineseName: GetChineseName(iata),
			Success:     true,
		}
		*results = append(*results, result)
		*found++
		if s.OnResult != nil {
			s.OnResult(result)
		}
	}
}

// emitProgress 上报进度（调用方需持有池锁）
func (s *Scanner) emitProgress(current, total, found int, startTime time.Time) {
	if s.OnProgress == nil {
		return
	}
	elapsed := time.Since(startTime).Seconds()
	speed := 0.0
	if elapsed > 0 {
		speed = float64(current) / elapsed
	}
	s.OnProgress(current, total, found, speed)
}

func (s *Scanner) log(msg string) {
	if s.OnLog != nil {
		s.OnLog(msg)
	}
}

// formatExcludedResults 限定模式的收尾日志行：所选机房之外被排除的结果按机房码汇总，
// 按数量降序、数量相同按机房码升序；没有排除时返回空串（不打日志）
func formatExcludedResults(excluded map[string]int) string {
	if len(excluded) == 0 {
		return ""
	}
	total := 0
	parts := make([]string, 0, len(excluded))
	for _, colo := range sortColosByCount(excluded) {
		parts = append(parts, fmt.Sprintf("%s %d 个", colo, excluded[colo]))
		total += excluded[colo]
	}
	return fmt.Sprintf("所选机房之外的 IP 未计入结果：%s，共 %d 个", strings.Join(parts, "，"), total)
}
