package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// 单个 IP 度量各阶段的超时时间
const (
	dialTimeout         = 2 * time.Second // TCP 建连超时
	handshakeTimeout    = 3 * time.Second // TLS 握手超时
	readResponseTimeout = 3 * time.Second // 发出请求到读完响应头的超时
)

// traceHost / tracePath Cloudflare trace 接口
const (
	traceHost = "speed.cloudflare.com"
	tracePath = "/cdn-cgi/trace"
)

// measureIP 对 ip:port 完成 建连→TLS握手→HTTP请求→读响应头 的完整度量。
// 延迟 = 发出请求前到响应头读取完成的耗时（毫秒，保留两位小数），
// 机房码 = 响应体 colo= 行。
// 任一步失败或超时、响应状态码非 200、取不到机房码时返回错误，该 IP 视为不可达。
func measureIP(ctx context.Context, ip string, port int) (float64, string, error) {
	addr := net.JoinHostPort(ip, strconv.Itoa(port))

	// 1. TCP 建连
	dialer := &net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return 0, "", err
	}
	defer conn.Close()

	// 2. TLS 握手（只走 TLS，不再回退明文 HTTP）
	tlsConn := tls.Client(conn, &tls.Config{
		InsecureSkipVerify: true,
		ServerName:         traceHost,
	})
	handshakeCtx, cancelHandshake := context.WithTimeout(ctx, handshakeTimeout)
	err = tlsConn.HandshakeContext(handshakeCtx)
	cancelHandshake()
	if err != nil {
		return 0, "", err
	}

	// 3. 发送请求并读取响应头，整体限时 readResponseTimeout
	requestCtx, cancelRequest := context.WithTimeout(ctx, readResponseTimeout)
	defer cancelRequest()
	_ = tlsConn.SetDeadline(time.Now().Add(readResponseTimeout))
	// context 取消时立刻收紧连接截止时间，让阻塞中的读写马上中断
	go func() {
		<-requestCtx.Done()
		_ = tlsConn.SetDeadline(time.Now())
	}()

	start := time.Now()
	req := "GET " + tracePath + " HTTP/1.1\r\nHost: " + traceHost + "\r\nUser-Agent: Mozilla/5.0\r\nConnection: close\r\n\r\n"
	if _, err := tlsConn.Write([]byte(req)); err != nil {
		return 0, "", err
	}

	reader := bufio.NewReader(tlsConn)
	resp, err := http.ReadResponse(reader, nil)
	latencyMs := math.Round(float64(time.Since(start).Microseconds())/10.0) / 100.0
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()

	// 响应状态码非 200 视为不可达
	if resp.StatusCode != http.StatusOK {
		return 0, "", fmt.Errorf("HTTP 状态码 %d", resp.StatusCode)
	}

	// 读取响应体（trace 内容很小，限制读取量即可）
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	colo := parseColoFromBody(string(body))
	if colo == "" {
		return 0, "", errors.New("未能获取机房码")
	}
	return latencyMs, colo, nil
}

// parseColoFromBody 从 /cdn-cgi/trace 响应体解析 colo= 行的机房码，
// 缺失、为空或 UNKNOWN 时返回空串。
func parseColoFromBody(body string) string {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "colo=") {
			continue
		}
		code := strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(line, "colo=")))
		if code == "" || code == "UNKNOWN" {
			continue
		}
		return code
	}
	return ""
}
