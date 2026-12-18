//go:build android

package main

import (
	"errors"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// emit 向前端推送事件。
// Wails v3 在只传一个参数时会把它单独取出来，而页面的兼容层固定按“参数数组”接收，
// 所以这里始终把整个切片当作一个参数传入。
func (a *App) emit(event string, data ...any) {
	application.Get().Event.Emit(event, data)
}

// saveDialog Android 没有系统的“另存为”对话框，这个版本不提供导出。
func (a *App) saveDialog(options saveDialogOptions) (string, error) {
	return "", errors.New("Android 版不支持导出结果")
}
