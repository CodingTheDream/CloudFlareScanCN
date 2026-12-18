package main

import (
	"context"
	"fmt"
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
	OnLog            func(msg string)
	OnProgress       func(current, total, found int, speed float64)
	OnResult         func(result ScanResult)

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

	if s.Version == 4 {
		// IPv4 两阶段：先线路探测（或读缓存），再按扫描计划执行
		s.runIPv4(ctx, &results, &found)
	} else {
		// IPv6 保持原有单阶段流程
		s.log(fmt.Sprintf("正在从Cloudflare IPv%d IP段生成随机IP... (端口: %d)", s.Version, s.Port))
		ips := generateIPv6List(s.V6Sample)
		if len(ips) == 0 {
			s.log(fmt.Sprintf("错误: 未能生成IPv%d IP列表", s.Version))
			return nil
		}
		s.log(fmt.Sprintf("已生成 %d 个随机IPv%d IP", len(ips), s.Version))
		s.log(fmt.Sprintf("开始延迟测试 %d 个IPv%d IP...", len(ips), s.Version))
		s.runMeasurePool(ctx, ips, len(ips), &found, s.handleScanResult(&results, &found))
	}

	s.log(fmt.Sprintf("扫描结束，共发现 %d 个可用IP", len(results)))
	if s.Version == 4 {
		s.logNearbyResults(results)
	}
	return results
}

// runIPv4 IPv4 两阶段扫描：先线路探测（或读缓存），再按扫描计划执行
func (s *Scanner) runIPv4(ctx context.Context, results *[]ScanResult, found *int) {
	sample := s.V4Sample
	if sample < 1 {
		sample = 1 // v4Sample ≤ 0 按 1 处理
	}

	// 阶段一：线路探测（缓存有效期内直接复用）
	blocks := splitIPv4Blocks()
	probe := cachedProbe(s.Port)
	if probe != nil {
		s.log(fmt.Sprintf("线路探测缓存命中 (端口: %d, %.0f 分钟前探测), 直接复用探测结果",
			s.Port, probeNow().Sub(probe.probedAt).Minutes()))
	} else {
		probe = s.runLineProbe(ctx, blocks)
		if ctx.Err() != nil {
			return // 探测阶段被停止：不再生成扫描计划
		}
	}

	// 阶段二：按扫描计划生成 IP 并度量
	plan := buildScanPlan(blocks, probe, sample)
	var ips []string
	if len(plan) == 0 {
		// 兜底：没有任何可达网块时退回原来的全量随机采样
		s.log("没有可达网块, 退回全量随机采样模式")
		ips = generateIPv4List(sample)
	} else {
		s.logPlan(plan)
		ips = planIPs(plan)
	}
	s.log(fmt.Sprintf("开始延迟测试 %d 个IPv4 IP...", len(ips)))
	s.runMeasurePool(ctx, ips, len(ips), found, s.handleScanResult(results, found))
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
// 度量失败视为不可达，延迟超上限的不保留
func (s *Scanner) handleScanResult(results *[]ScanResult, found *int) func(ip string, latency float64, iata string, err error) {
	return func(ip string, latency float64, iata string, err error) {
		if err != nil || latency > float64(s.LatencyThreshold) {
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
