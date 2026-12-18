package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseColoFromBody(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"标准响应体", "fl=1.2.3.4\r\nh=speed.cloudflare.com\r\ncolo=SIN\r\nhttp=h2\r\n", "SIN"},
		{"小写转大写", "colo=sin\r\n", "SIN"},
		{"前后空白", "  colo= HKG \r\n", "HKG"},
		{"LF换行", "colo=nrt\n", "NRT"},
		{"没有colo行", "fl=1.2.3.4\r\nip=1.2.3.4\r\n", ""},
		{"colo为空", "colo=\r\n", ""},
		{"colo为UNKNOWN", "colo=UNKNOWN\r\n", ""},
		{"前缀不匹配", "xcolo=SIN\r\n", ""},
		{"空字符串", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseColoFromBody(tt.body); got != tt.want {
				t.Errorf("parseColoFromBody(%q) = %q, 期望 %q", tt.body, got, tt.want)
			}
		})
	}
}

// TestMeasureIP 用本地 TLS 测试服务验证完整度量流程
func TestMeasureIP(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		body     string
		header   http.Header
		wantErr  bool
		wantColo string
	}{
		{
			name:     "200带机房码成功",
			status:   http.StatusOK,
			body:     "fl=1.2.3.4\r\ncolo=SIN\r\n",
			wantColo: "SIN",
		},
		{
			name:    "500视为不可达",
			status:  http.StatusInternalServerError,
			body:    "Internal Server Error",
			wantErr: true,
		},
		{
			name:    "200无机房码报错",
			status:  http.StatusOK,
			body:    "fl=1.2.3.4\r\nip=1.2.3.4\r\n",
			wantErr: true,
		},
		{
			name:    "200只有cf-ray头不回退",
			status:  http.StatusOK,
			body:    "fl=1.2.3.4\r\n",
			header:  http.Header{"Cf-Ray": {"8a1b2c3d4e5f6789-HKG"}},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for k, vs := range tt.header {
					for _, v := range vs {
						w.Header().Add(k, v)
					}
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()
			port := srv.Listener.Addr().(*net.TCPAddr).Port
			latency, colo, err := measureIP(context.Background(), "127.0.0.1", port)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("期望报错, 实际成功: latency=%v colo=%q", latency, colo)
				}
				return
			}
			if err != nil {
				t.Fatalf("期望成功, 实际报错: %v", err)
			}
			if colo != tt.wantColo {
				t.Errorf("机房码 = %q, 期望 %q", colo, tt.wantColo)
			}
			// 回环地址上往返可短于 10 微秒，保留两位小数后可能为 0，只断言不为负
			if latency < 0 {
				t.Errorf("延迟 = %v, 不应为负", latency)
			}
		})
	}
}

func TestIsTLSPort(t *testing.T) {
	tests := []struct {
		name string
		port int
		want bool
	}{
		{"443", 443, true},
		{"2053", 2053, true},
		{"2083", 2083, true},
		{"2087", 2087, true},
		{"2096", 2096, true},
		{"8443", 8443, true},
		{"80明文", 80, false},
		{"8080明文", 8080, false},
		{"2052明文", 2052, false},
		{"2082明文", 2082, false},
		{"2086明文", 2086, false},
		{"8880明文", 8880, false},
		{"0", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isTLSPort(tt.port); got != tt.want {
				t.Errorf("isTLSPort(%d) = %v, 期望 %v", tt.port, got, tt.want)
			}
		})
	}
}
