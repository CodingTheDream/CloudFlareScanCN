package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// /service.js 必须交出“包路径.App.”，算法和 Wails v3 登记方法时的一样。
// 这里只能验证算法和服务本身：测试二进制里的包路径是模块路径，真正的共享库里是 "main"
// （原因见 boundServiceName 的说明），所以真机上的名字由程序自己算，不靠这个测试的数值。
func TestServiceScriptExposesBoundServiceName(t *testing.T) {
	handler := withServiceScript(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, serviceScriptPath, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("%s 返回 %d，期望 200", serviceScriptPath, rec.Code)
	}
	want := "export const SERVICE = " + strconv.Quote(reflect.TypeOf(&App{}).Elem().PkgPath()+".App.") + ";\n"
	if got := rec.Body.String(); got != want {
		t.Errorf("%s 内容是 %q，期望 %q", serviceScriptPath, got, want)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/javascript") {
		t.Errorf("Content-Type 是 %q，应为 JavaScript 类型（页面按 ES 模块导入它）", ct)
	}

	// 其它路径原样交给后面的静态文件服务
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/shim.js", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("/shim.js 返回 %d，应原样交给静态文件服务", rec.Code)
	}
}

// 兼容层从 /service.js 导入方法全名前缀，不自己写死；六个后端方法都要登记。
func TestAndroidShimUsesServiceScript(t *testing.T) {
	shim, err := os.ReadFile("android/web/shim.js")
	if err != nil {
		t.Fatalf("读取兼容层失败: %v", err)
	}
	if !strings.Contains(string(shim), "from '"+serviceScriptPath+"';") {
		t.Errorf("shim.js 没有从 %s 导入 SERVICE", serviceScriptPath)
	}
	for _, literal := range []string{"'cf-scanner.App.'", "'main.App.'", `"cf-scanner.App."`, `"main.App."`} {
		if strings.Contains(string(shim), literal) {
			t.Errorf("shim.js 写死了服务名 %s，应改为从 %s 导入", literal, serviceScriptPath)
		}
	}
	// 服务以指针形式登记，导出方法也大多定义在指针上
	appType := reflect.TypeOf(&App{})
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
