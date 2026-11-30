// Package ui is the GTK4 window. Backend calls run in goroutines; widgets are
// touched only on the GTK main loop.
package ui

import (
	"errors"
	"fmt"
	"os"

	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"hotspothc/internal/devices"
	"hotspothc/internal/hotspot"
	"hotspothc/internal/settings"
)

const appID = "io.github.hotspothc"

// row is one device. Rows are kept per MAC and updated in place, so a name
// being typed isn't destroyed by a refresh.
type row struct {
	box                   *gtk.ListBoxRow
	name                  *gtk.EditableLabel
	state, address, usage *gtk.Label
	shown                 hotspot.Device
}

type window struct {
	win           *gtk.ApplicationWindow
	mgr           *hotspot.Manager
	path          string
	prefs         settings.Settings
	status        hotspot.Status
	plan          hotspot.Plan
	busy, polling bool
	toggle        *gtk.Button
	errLabel      *gtk.Label
	ssid          *gtk.Entry
	password      *gtk.PasswordEntry
	count, total  *gtk.Label
	list          *gtk.ListBox
	qrCode        *gtk.Image
	qrShown       string
	rows          map[string]*row
	order         string
	opError       string // from the last Start/Stop; kept until the next one
}

// Run starts the application. It is always dark: GTK_THEME overrides the
// desktop's theme, and our CSS outranks the user's gtk.css.
func Run() int {
	os.Setenv("GTK_THEME", "Default:dark")
	app := gtk.NewApplication(appID, gio.ApplicationFlagsNone)
	var w *window
	app.ConnectActivate(func() {
		if w == nil {
			w = build(app, hotspot.New(nil))
		}
		w.win.Present()
	})
	return app.Run(nil)
}

func label(text string, classes ...string) *gtk.Label {
	l := gtk.NewLabel(text)
	l.SetWrap(true)
	l.SetXAlign(0)
	for _, c := range classes {
		l.AddCSSClass(c)
	}
	return l
}

func build(app *gtk.Application, mgr *hotspot.Manager) *window {
	w := &window{win: gtk.NewApplicationWindow(app), mgr: mgr, rows: map[string]*row{}}

	provider := gtk.NewCSSProvider()
	provider.LoadFromString(css)
	gtk.StyleContextAddProviderForDisplay(gdk.DisplayGetDefault(), provider, gtk.STYLE_PROVIDER_PRIORITY_USER+1)

	var loadErr error
	w.path, loadErr = settings.Path()
	w.prefs = settings.Defaults()
	if loadErr == nil {
		w.prefs, loadErr = settings.LoadOrImport(w.path)
	}

	w.win.SetTitle("Hotspothc")
	w.win.SetDefaultSize(460, 780)

	root := gtk.NewBox(gtk.OrientationVertical, 10)
	root.SetMarginTop(18)
	root.SetMarginBottom(18)
	root.SetMarginStart(18)
	root.SetMarginEnd(18)

	w.toggle = gtk.NewButtonWithLabel("Başlat")
	w.toggle.AddCSSClass("big")
	w.toggle.AddCSSClass("suggested-action")
	w.toggle.SetHAlign(gtk.AlignCenter)
	w.toggle.SetSensitive(false)
	w.toggle.ConnectClicked(w.onToggle)
	w.errLabel = label("", "errorbox")
	w.errLabel.SetSelectable(true)
	w.errLabel.SetVisible(false)

	w.ssid = gtk.NewEntry()
	w.ssid.SetText(w.prefs.SSID)
	w.password = gtk.NewPasswordEntry()
	w.password.SetShowPeekIcon(true)
	w.password.SetText(w.prefs.Password)

	head := gtk.NewBox(gtk.OrientationHorizontal, 8)
	title := label("Cihazlar", "heading")
	title.SetHExpand(true)
	w.count = label(fmt.Sprintf("0/%d", devices.MaxClients), "heading")
	head.Append(title)
	head.Append(w.count)
	w.total = label(usage(0, 0))

	w.list = gtk.NewListBox()
	w.list.SetSelectionMode(gtk.SelectionNone)
	w.list.SetPlaceholder(label("Cihaz yoxdur", "dim-label", "empty"))
	scroll := gtk.NewScrolledWindow()
	scroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	scroll.SetChild(w.list)
	scroll.SetVExpand(true)
	scroll.SetMinContentHeight(160)

	// The code phones scan to join; it follows the two fields.
	w.qrCode = gtk.NewImage()
	w.qrCode.SetPixelSize(150) // fixed: a picture would grow with the window
	w.qrCode.SetHAlign(gtk.AlignCenter)
	w.ssid.ConnectChanged(w.updateQR)
	w.password.ConnectChanged(w.updateQR)
	w.updateQR()

	field := func(name string) *gtk.Label {
		l := label(name, "heading")
		l.SetMarginTop(4)
		return l
	}

	for _, c := range []gtk.Widgetter{w.toggle, w.errLabel, field("SSID"), w.ssid, field("Şifrə"), w.password, head, w.total, scroll, w.qrCode} {
		root.Append(c)
	}
	w.win.SetChild(root)
	w.win.ConnectCloseRequest(func() bool {
		if w.busy {
			w.showError("Əməliyyat bitənə qədər gözləyin.")
			return true
		}
		w.save()
		return false
	})

	if loadErr != nil {
		w.opError = "Parametrlər oxunmadı: " + loadErr.Error()
		w.showError(w.opError)
	}
	w.refresh()
	glib.TimeoutSecondsAdd(3, func() bool {
		w.refresh()
		return true
	})
	return w
}

func (w *window) updateQR() {
	cfg := w.config()
	if payload := wifiPayload(cfg); payload != w.qrShown {
		w.qrShown = payload
		image := qrImage(cfg)
		w.qrCode.SetVisible(image != nil)
		if image == nil {
			return
		}
		texture, err := gdk.NewTextureFromBytes(glib.NewBytesWithGo(image))
		if err != nil {
			w.qrCode.SetVisible(false)
			w.showError("QR kod yaradılmadı: " + err.Error())
			return
		}
		w.qrCode.SetFromPaintable(texture)
	}
}

func (w *window) showError(text string) {
	w.errLabel.SetText(text)
	w.errLabel.SetVisible(text != "")
}

// config is what Start uses. Everything but the name and password is automatic.
func (w *window) config() hotspot.Config {
	return hotspot.Config{SSID: w.ssid.Text(), Password: w.password.Text(), Band: "auto", Share: true}
}

func (w *window) save() {
	if w.path == "" {
		return
	}
	w.prefs = settings.Settings{Config: w.config(), RememberPassword: true}
	if err := settings.Save(w.path, w.prefs); err != nil {
		w.showError("Parametrlər saxlanmadı: " + err.Error())
	}
}

// refresh polls the system off the main loop.
func (w *window) refresh() {
	if w.busy || w.polling {
		return
	}
	w.polling = true
	cfg := w.config() // widgets are read on the main loop
	go func() {
		st, serr := w.mgr.Status()
		var plan hotspot.Plan
		var blocked error
		if serr == nil && !st.Active && !st.Stale {
			plan, blocked = w.mgr.Preview(cfg)
		}
		report, derr := w.mgr.Devices(st)
		glib.IdleAdd(func() {
			w.polling = false
			if w.busy {
				return
			}
			w.plan = plan
			w.setStatus(st, blocked)
			if derr == nil {
				w.setDevices(report)
			}
			// One problem at a time, the most important first.
			text := w.opError
			for _, err := range []error{serr, blocked, derr} {
				if text == "" && err != nil {
					text = err.Error()
				}
			}
			if text == "" && !st.Active {
				text = st.Reason // why it was switched off by itself
			}
			w.showError(text)
		})
	}()
}

func (w *window) setStatus(st hotspot.Status, blocked error) {
	w.status = st
	idle := !st.Active && !st.Stale
	text, class := "Başlat", "suggested-action"
	if st.Active {
		text, class = "Dayandır", "destructive-action"
	} else if st.Stale {
		text = "Təmizlə"
	}
	w.toggle.RemoveCSSClass("suggested-action")
	w.toggle.RemoveCSSClass("destructive-action")
	w.toggle.AddCSSClass(class)
	w.toggle.SetLabel(text)
	w.toggle.SetSensitive(!idle || blocked == nil)
	tip := ""
	if idle && w.plan.Concurrent {
		tip = "Wi-Fi bağlantınız qoşulu qalacaq"
	}
	w.toggle.SetTooltipText(tip)
	w.ssid.SetSensitive(idle)
	w.password.SetSensitive(idle)
}

func size(n uint64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v, i := float64(n), 0
	for v >= 1024 && i < len(units)-1 {
		v, i = v/1024, i+1
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

// usage is seen from the devices: ↓ downloaded, ↑ uploaded.
func usage(up, down uint64) string {
	return fmt.Sprintf("↓ %s   ↑ %s   Cəmi %s", size(down), size(up), size(up+down))
}

func (w *window) newRow(mac string) *row {
	r := &row{box: gtk.NewListBoxRow(), name: gtk.NewEditableLabel(""),
		state: label(""), address: label("", "dim-label"), usage: label("")}
	r.box.SetActivatable(false)
	r.name.SetHExpand(true)
	r.name.SetTooltipText("Adı dəyişmək üçün klikləyin, Enter ilə saxlayın")
	r.name.NotifyProperty("editing", func() {
		if r.name.Editing() {
			return
		}
		typed := devices.Clean(r.name.Text())
		if typed == r.shown.Name {
			return
		}
		if typed == r.shown.MAC {
			typed = ""
		}
		if err := w.mgr.Rename(mac, typed); err != nil {
			w.showError("Ad saxlanmadı: " + err.Error())
		}
		w.refresh()
	})
	r.address.SetEllipsize(pango.EllipsizeEnd)
	r.address.SetSelectable(true)
	top := gtk.NewBox(gtk.OrientationHorizontal, 8)
	top.Append(r.name)
	top.Append(r.state)
	box := gtk.NewBox(gtk.OrientationVertical, 3)
	box.AddCSSClass("device")
	for _, c := range []gtk.Widgetter{top, r.address, r.usage} {
		box.Append(c)
	}
	r.box.SetChild(box)
	return r
}

func (w *window) setDevices(report hotspot.DeviceReport) {
	w.count.SetText(fmt.Sprintf("%d/%d", report.Connected, devices.MaxClients))
	w.total.SetText(usage(report.Up, report.Down))
	order := ""
	for _, d := range report.Devices {
		order += d.MAC + " "
		r := w.rows[d.MAC]
		if r == nil {
			r = w.newRow(d.MAC)
			w.rows[d.MAC] = r
		}
		r.shown = d
		if !r.name.Editing() && r.name.Text() != d.Name {
			r.name.SetText(d.Name)
		}
		r.state.RemoveCSSClass("on")
		r.state.RemoveCSSClass("dim-label")
		if d.Connected {
			r.state.SetText("● Qoşulu")
			r.state.AddCSSClass("on")
		} else {
			r.state.SetText("Ayrılıb")
			r.state.AddCSSClass("dim-label")
		}
		ip := d.IP
		if ip == "" {
			ip = "IP məlum deyil"
		}
		r.address.SetText(ip + "   " + d.MAC)
		r.usage.SetText(usage(d.Up, d.Down))
	}
	if order == w.order {
		return
	}
	for _, r := range w.rows {
		if r.name.Editing() {
			return // reorder after the user finishes typing
		}
	}
	w.order = order
	w.list.RemoveAll()
	for _, d := range report.Devices {
		w.list.Append(w.rows[d.MAC].box)
	}
}

func (w *window) onToggle() {
	if w.status.Active || w.status.Stale {
		w.do("Dayandırılır…", w.mgr.Stop)
		return
	}
	w.save()
	cfg := w.config()
	concurrent := w.plan.Concurrent
	w.do("Başladılır…", func() error {
		if !concurrent {
			err := w.mgr.Start(cfg)
			if !errors.Is(err, hotspot.ErrNeedsConsent) {
				return err
			}
		}
		return w.mgr.StartConcurrent(cfg, 0)
	})
}

// do runs one state-changing operation in the background.
func (w *window) do(title string, op func() error) {
	if w.busy {
		return
	}
	w.busy = true
	w.toggle.SetSensitive(false)
	w.toggle.SetLabel(title)
	w.ssid.SetSensitive(false)
	w.password.SetSensitive(false)
	w.opError = ""
	w.showError("")
	go func() {
		err := op()
		glib.IdleAdd(func() {
			w.busy = false
			if err != nil {
				w.opError = err.Error()
				w.showError(w.opError)
			}
			w.refresh()
		})
	}()
}
