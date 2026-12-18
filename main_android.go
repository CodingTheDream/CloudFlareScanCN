//go:build android

package main

import (
	"embed"
	"io/fs"
	"log"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// 桌面版的前端产物。Android 版直接复用同一份界面。
//
//go:embed all:frontend/dist
var frontendAssets embed.FS

// Android 专用的入口页和兼容层（index.html、shim.js、android.css），叠在桌面产物之上。
//
//go:embed all:android/web
var androidWebAssets embed.FS

// overlayFS 把一组文件叠在另一个文件系统之上：同名的文件优先使用上层的。
type overlayFS struct {
	base fs.FS
	top  fs.FS
}

func (o overlayFS) Open(name string) (fs.File, error) {
	if file, err := o.top.Open(name); err == nil {
		return file, nil
	}
	return o.base.Open(name)
}

func init() {
	// 以共享库方式编译时 main 不会被自动调用，需要登记给框架，由它在应用启动时回调
	application.RegisterAndroidMain(main)
}

func main() {
	app := application.New(application.Options{
		Name:        "CloudFlare Scan CN",
		Description: "Cloudflare 优选 IP 扫描测速工具（大陆版）",
		Services: []application.Service{
			application.NewService(NewApp()),
		},
		Assets: application.AssetOptions{
			// 页面先从 /service.js 拿到后端方法的全名前缀，再由 shim.js 调用（原因见 boundServiceName）
			Handler: withServiceScript(application.AssetFileServerFS(overlayFS{
				base: mustSub(frontendAssets, "frontend/dist"),
				top:  mustSub(androidWebAssets, "android/web"),
			})),
		},
	})

	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "CloudFlare Scan CN",
		URL:              "/",
		BackgroundColour: application.NewRGB(249, 250, 251),
	})

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

// mustSub 取出 embed.FS 的子目录；路径写死在代码里，取不到说明目录被挪走了。
func mustSub(efs embed.FS, dir string) fs.FS {
	sub, err := fs.Sub(efs, dir)
	if err != nil {
		log.Fatalf("嵌入的前端目录不存在: %s", dir)
	}
	return sub
}
