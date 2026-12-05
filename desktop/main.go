// BerthPort 桌面端：在进程内启动 BerthPort 服务，窗口通过 mygo:// 协议直接调用它，
// 不开管理端口（只有节点代理端口）；关闭窗口时缩到托盘，从托盘或菜单退出时才停止服务
package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"berthport/app"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
)

//go:embed resources/tray.png
var trayIcon []byte

// 退出时等待服务停止的最长时间
const stopTimeout = 10 * time.Second

func main() {
	mygo.Use(updater.New(updater.Options{Language: "zh-CN"}))
	dev := mygo.IsDev()
	cfg, err := loadConfig(dev)

	desk := &desktop{}
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan http.Handler, 1)
	done := make(chan error, 1)
	if err == nil {
		go func() {
			done <- app.RunWith(ctx, cfg, app.Options{
				// 开发时 Vite 需要把 /api 转发到本机端口；正式版不监听任何管理端口
				Listen:  dev,
				Desktop: desk,
				OnReady: func(_ string, h http.Handler) { ready <- h },
			})
		}()
	} else {
		done <- err
	}

	var win *mygo.Window
	var quitting bool
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) {
		quitting = true
		// 停止服务，释放内核占用的代理端口
		cancel()
		select {
		case <-done:
		case <-time.After(stopTimeout):
			slog.Warn("berthport did not stop in time")
		}
	})
	mygo.App.OnQuitCanceled(func() { quitting = false })
	// 点击 Dock 图标（macOS）时重新显示窗口
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if win != nil && !hasVisibleWindows {
			win.Show()
		}
	})

	mygo.App.WhenReady(func() {
		var handler http.Handler
		select {
		case handler = <-ready:
		case err := <-done:
			mygo.Dialog.Error("泊口启动失败", startError(err))
			mygo.App.Quit()
			return
		}
		// 页面和 /api 都由进程内的处理器响应（开发时窗口加载 devUrl，不经过这里）
		if err := mygo.Protocol.Handle("mygo", handler); err != nil {
			mygo.Dialog.Error("泊口启动失败", err.Error())
			mygo.App.Quit()
			return
		}

		win = mygo.NewWindow(mygo.WindowOptions{
			Title:     "泊口 · BerthPort",
			Width:     1200,
			Height:    800,
			MinWidth:  800,
			MinHeight: 560,
			StateKey:  "main",
			URL:       "/",
			// 开机自动启动时只在托盘运行，不弹出窗口
			Hidden: mygo.App.WasOpenedAtLogin(),
		})
		// 关闭窗口只是隐藏，内核继续运行
		win.OnClose(func(e *mygo.CloseEvent) {
			if !quitting {
				e.PreventDefault()
				win.Hide()
			}
		})
		show := func() {
			win.Show()
			win.Focus()
		}
		if err := desk.newTray(show); err != nil {
			slog.Warn("create tray icon failed", "err", err)
		}
		slog.Info("window opened", "dev", dev)
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// desktop 实现 app.Desktop：开机自启，与托盘菜单的勾选状态保持同步
type desktop struct {
	loginItem *mygo.MenuItem
}

func (d *desktop) OpenAtLogin() bool { return mygo.App.OpenAtLogin() }

func (d *desktop) CanUpdate() bool { return mygo.Updater.Enabled() }

func (d *desktop) CheckForUpdates() error {
	if !d.CanUpdate() {
		return mygo.Shell.OpenExternal("https://github.com/mir-xiong/BerthPort/releases/latest")
	}
	updater.CheckForUpdates()
	return nil
}

func (d *desktop) SetOpenAtLogin(open bool) error {
	if err := mygo.App.SetOpenAtLogin(open); err != nil {
		return fmt.Errorf("设置开机自动启动失败：%w", err)
	}
	if d.loginItem != nil {
		d.loginItem.SetChecked(mygo.App.OpenAtLogin())
	}
	return nil
}

func (d *desktop) newTray(show func()) error {
	d.loginItem = &mygo.MenuItem{
		Label:   "开机自动启动",
		Type:    mygo.MenuItemCheckbox,
		Checked: mygo.App.OpenAtLogin(),
		// 点击前勾选状态已切换
		Click: func(it *mygo.MenuItem, _ *mygo.Window) {
			if err := d.SetOpenAtLogin(it.Checked); err != nil {
				slog.Warn("set open at login failed", "err", err)
				it.SetChecked(!it.Checked)
				mygo.Dialog.Error("开机自动启动", err.Error())
			}
		},
	}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "打开泊口", Click: func(*mygo.MenuItem, *mygo.Window) { show() }},
		{Label: "检查更新…", Click: func(*mygo.MenuItem, *mygo.Window) {
			if err := d.CheckForUpdates(); err != nil {
				mygo.Dialog.Error("检查更新", err.Error())
			}
		}},
		d.loginItem,
		mygo.Separator(),
		{Label: "退出泊口", Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }},
	})
	_, err := mygo.NewTray(mygo.TrayOptions{
		ID:             "main",
		Icon:           trayIcon,
		IconIsTemplate: true,
		ToolTip:        "泊口 · BerthPort",
		Menu:           menu,
	})
	return err
}

// loadConfig 读取配置并调整为桌面端：管理端口（仅开发时有）只监听本机；正式版数据放在系统用户配置目录
func loadConfig(dev bool) (*app.Config, error) {
	path := ""
	// mygo dev 在 desktop 目录启动应用，与 Vite 一样读取项目根目录的 .env
	if dev && os.Getenv("BERTHPORT_CONFIG") == "" {
		if _, err := os.Stat("../.env"); err == nil {
			path = "../.env"
		}
	}
	cfg, err := app.LoadConfig(path)
	if err != nil {
		return nil, err
	}
	cfg.Host = "127.0.0.1"
	// 开发时端口必须与 Vite 的转发目标一致，被占用时直接报错
	if dev {
		return cfg, nil
	}

	if os.Getenv("BERTHPORT_DATA_DIR") == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("locate user config dir: %w", err)
		}
		defaultDSN := filepath.Join(cfg.DataDir, "berthport.db")
		cfg.DataDir = filepath.Join(dir, "BerthPort")
		// 只调整默认的 SQLite 路径，不改用户配置的数据库
		if cfg.DBType == "sqlite" && cfg.DBDSN == defaultDSN {
			cfg.DBDSN = filepath.Join(cfg.DataDir, "berthport.db")
		}
	}
	return cfg, nil
}

func startError(err error) string {
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "listen" {
		return fmt.Sprintf("开发端口被占用：%v\n\n请关闭占用该端口的程序（例如正在运行的 make dev）后重试。", err)
	}
	return err.Error()
}
