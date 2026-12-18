//go:build !android

package main

import (
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// emit 向前端推送事件，data 逐个作为事件参数传给页面的监听函数。
func (a *App) emit(event string, data ...any) {
	runtime.EventsEmit(a.ctx, event, data...)
}

// saveDialog 弹出系统的“另存为”对话框，返回保存路径；用户取消时返回空串。
func (a *App) saveDialog(options saveDialogOptions) (string, error) {
	return runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		DefaultDirectory: ".",
		DefaultFilename:  options.defaultFilename,
		Title:            options.title,
		Filters: []runtime.FileFilter{
			{DisplayName: options.filterName, Pattern: options.filterPattern},
		},
	})
}
