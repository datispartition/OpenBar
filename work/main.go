//go:build !signalbot

// Command candle is a candlestick chart of Binance's spot markets.
package main

import (
	"net/http"
	"os"
	"path/filepath"
	"time"
	_ "time/tzdata" // the zones the settings offer, on machines without Go

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"candle/lang"
	"candle/market"
	"candle/secret"
)

func main() {
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	hideAppFiles()
	file := settingsPath()
	if file != "" {
		vault = secret.System(filepath.Dir(file))
	}
	// MyGo's updater asks GitHub with http.DefaultClient: the system proxy
	// for it too.
	http.DefaultTransport.(*http.Transport).Proxy = market.SystemProxy
	tr := http.DefaultTransport.(*http.Transport).Clone()
	bin := market.Binance{HTTP: &http.Client{Transport: tr, Timeout: 30 * time.Second}}
	var win *mygo.Window
	set := loadSettings(file)
	applyTheme(set.Chart.Theme)
	// Goroutines can post before WhenReady below has made win (seen on
	// Windows); WhenReady queues them until then and runs them after it.
	a := newApplication(set, file, bin, func(fn func()) {
		mygo.App.WhenReady(func() { win.Update(fn) })
	})
	a.postModel = mygo.App.WhenReady
	a.upd = myGoUpdates()
	a.icons.dir = iconDir()
	a.notifyDesktop = func(title, body string) {
		mygo.NewNotification(mygo.NotificationOptions{Title: title, Body: body}).Show()
	}
	a.copyText = mygo.Clipboard.WriteText
	a.copyImage = mygo.Clipboard.WriteImage
	a.saveImage = func(name string, png []byte) (string, error) {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent: win, Title: lang.T("保存图表图片"), DefaultPath: name,
			Filters: []mygo.FileFilter{{Name: "PNG", Extensions: []string{"png"}}},
		})
		if err != nil || path == "" {
			return "", err
		}
		return path, os.WriteFile(path, png, 0o644)
	}
	a.saveCSV = func(name string, data []byte) (string, error) {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent: win, Title: lang.T("导出 CSV 数据"), DefaultPath: name,
			Filters: []mygo.FileFilter{{Name: "CSV", Extensions: []string{"csv"}}},
		})
		if err != nil || path == "" {
			return "", err
		}
		return path, os.WriteFile(path, data, 0o644)
	}
	a.saveXLSX = func(name string, data []byte) (string, error) {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent: win, Title: lang.T("导出 Excel 文件"), DefaultPath: name,
			Filters: []mygo.FileFilter{{Name: "Excel", Extensions: []string{"xlsx"}}},
		})
		if err != nil || path == "" {
			return "", err
		}
		return path, os.WriteFile(path, data, 0o644)
	}
	jsonFiles := []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}}
	a.syncer.saveFile = func(name string, data []byte) (string, error) {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: lang.T("导出配置"), DefaultPath: name, Filters: jsonFiles})
		if err != nil || path == "" {
			return "", err
		}
		return path, os.WriteFile(path, data, 0o644)
	}
	a.syncer.openFile = func() ([]byte, error) {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: lang.T("导入配置"), Filters: jsonFiles})
		if err != nil || len(paths) == 0 {
			return nil, err
		}
		return os.ReadFile(paths[0])
	}
	a.sharing.saveFile = func(name string, data []byte) (string, error) {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: lang.T("导出快照文件"), DefaultPath: name, Filters: jsonFiles})
		if err != nil || path == "" {
			return "", err
		}
		return path, os.WriteFile(path, data, 0o644)
	}
	a.sharing.openFile = func() ([]byte, error) {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: lang.T("导入快照文件"), Filters: jsonFiles})
		if err != nil || len(paths) == 0 {
			return nil, err
		}
		return os.ReadFile(paths[0])
	}
	a.syncer.pickDir = func() (string, error) {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: lang.T("选择同步文件夹"), Directory: true, CreateDirectories: true})
		if err != nil || len(paths) == 0 {
			return "", err
		}
		return paths[0], nil
	}
	// English for those who read no Chinese; Traditional Chinese readers
	// get OpenBar's Simplified, and MyGo's own controls in Traditional.
	// This customized build keeps the complete interface in English.
	mygo.App.SetLanguages("en")
	a.lang = language{chosen: mygo.App.ChosenLocale, choose: mygo.App.SetLocale}
	mygo.App.OnLocaleChanged(func(tag string) {
		lang.Set(tag)
		a.publishUI()
		a.setMenu()
	})
	mygo.App.OnSecondInstance(func([]string, string) {
		if win != nil {
			win.Show()
			win.Restore()
			win.Focus()
		}
	})
	mygo.App.WhenReady(func() {
		lang.Set(mygo.App.Locale())
		a.setMenu()
		win = mygo.NewWindow(mygo.WindowOptions{
			Title: "OpenBar", Width: 1320, Height: 820, MinWidth: 960, MinHeight: 560, StateKey: "main",
			TitleBarStyle: mygo.TitleBarHidden, TitleBarHeight: tabBarHeight,
			TrafficLightPosition: &mygo.Point{X: 13, Y: trafficLightY},
			Content:              ui.View(a.render),
		})
		win.OnClosed(a.shutdown)
		a.start()
	})
	if err := mygo.App.Run(); err != nil {
		os.Exit(1)
	}
}
