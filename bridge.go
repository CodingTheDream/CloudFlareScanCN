package main

// 本文件不区分平台，定义桌面版与 Android 版各自实现的那部分接口。
// 桌面版基于 Wails v2，见 bridge_desktop.go；Android 版基于 Wails v3，见 bridge_android.go。

// saveDialogOptions 是“另存为”对话框的参数。
type saveDialogOptions struct {
	defaultFilename string
	title           string
	filterName      string
	filterPattern   string
}
