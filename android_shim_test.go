package main

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// Android 版的兼容层（android/web/shim.js）靠字符串拼出后端方法的全名
// （模块路径.类型名.方法名）。模块路径或方法名变了，这里要第一个报出来。
func TestAndroidShimMethodNames(t *testing.T) {
	shim, err := os.ReadFile("android/web/shim.js")
	if err != nil {
		t.Fatalf("读取兼容层失败: %v", err)
	}
	// 服务以指针形式登记，导出方法也大多定义在指针上
	appType := reflect.TypeOf(&App{})
	service := appType.Elem().PkgPath() + ".App."
	if !strings.Contains(string(shim), "'"+service+"'") {
		t.Errorf("shim.js 里的服务名不是 %q", service)
	}
	for _, method := range []string{
		"StartScan", "StopScan", "StartRegionSpeedTest", "StartFullSpeedTest", "StopSpeedTest", "ExportResults",
	} {
		if _, ok := appType.MethodByName(method); !ok {
			t.Errorf("App 没有导出方法 %s", method)
		}
		if !strings.Contains(string(shim), "'"+method+"'") {
			t.Errorf("shim.js 没有登记方法 %s", method)
		}
	}
}

// Android 的入口页是桌面前端入口页的副本，前端产物换了文件名时要跟着改。
func TestAndroidIndexReferencesExistingFiles(t *testing.T) {
	index, err := os.ReadFile("android/web/index.html")
	if err != nil {
		t.Fatalf("读取 Android 入口页失败: %v", err)
	}
	refs := regexp.MustCompile(`(?:src|href)="(/[^"]+)"`).FindAllStringSubmatch(string(index), -1)
	if len(refs) == 0 {
		t.Fatal("Android 入口页没有引用任何文件")
	}
	for _, ref := range refs {
		path := strings.TrimPrefix(ref[1], "/")
		var file string
		switch path {
		case "wails/runtime.js": // 由 Wails v3 在运行时提供
			continue
		case "shim.js", "android.css":
			file = "android/web/" + path
		default:
			file = "frontend/dist/" + path
		}
		if _, err := os.Stat(file); err != nil {
			t.Errorf("入口页引用的 /%s 不存在（应位于 %s）", path, file)
		}
	}
}
