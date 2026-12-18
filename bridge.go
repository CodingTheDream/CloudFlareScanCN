package main

import (
	"net/http"
	"reflect"
	"strconv"
)

// 本文件不区分平台，定义桌面版与 Android 版各自实现的那部分接口。
// 桌面版基于 Wails v2，见 bridge_desktop.go；Android 版基于 Wails v3，见 bridge_android.go。

// saveDialogOptions 是“另存为”对话框的参数。
type saveDialogOptions struct {
	defaultFilename string
	title           string
	filterName      string
	filterPattern   string
}

// serviceScriptPath 是 Android 版向后端取“方法全名前缀”的脚本地址，由兼容层 shim.js 导入。
const serviceScriptPath = "/service.js"

// boundServiceName 返回后端方法全名的前缀（包路径.类型名.），算法和 Wails v3 登记方法时用的完全一样。
//
// 不能写死，也不能靠包内测试里的反射结果去推断：Go 工具链对 main 包固定用 `-p main` 编译，
// 所以真正的程序里前缀是 "main.App."；而 go test 把被测包当库编译，测试里看到的是模块路径
// "cf-scanner.App."（2026-12-19 真机上因此调用全部失败）。
func boundServiceName() string {
	return reflect.TypeOf(&App{}).Elem().PkgPath() + ".App."
}

// withServiceScript 在静态文件服务前面加一个动态生成的脚本，把方法全名前缀交给页面。
func withServiceScript(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != serviceScriptPath {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		_, _ = w.Write([]byte("export const SERVICE = " + strconv.Quote(boundServiceName()) + ";\n"))
	})
}
