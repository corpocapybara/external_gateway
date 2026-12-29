//go:build windows

package main

import (
	"encoding/base64"
	"log"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf16"

	"golang.org/x/sys/windows/registry"
)

// psSender is Windows PowerShell's app id, used when Windows refuses our own.
const psSender = `{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe`

const toastGroup = "signin"

// instanceID names one instance by its data folder (EG0131 D1).
func instanceID(dataDir string) string {
	return sha256Hex(strings.ToLower(absPath(dataDir)))[:16]
}

func absPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs // Abs cleans
	}
	return filepath.Clean(p)
}

func senderName(id string) string { return "ExternalGateway." + id }
func linkType(id string) string   { return "externalgateway-" + id }

// senderKey is the registry key, under a root, that names a sender.
func senderKey(id string) string { return `Software\Classes\AppUserModelId\` + senderName(id) }

func setStrings(root registry.Key, path string, values ...[2]string) error {
	k, _, err := registry.CreateKey(root, path, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	for _, v := range values {
		if err := k.SetStringValue(v[0], v[1]); err != nil {
			return err
		}
	}
	return nil
}

// registerSender makes Windows show the notifications as "External Gateway" (EG0131 D2).
func registerSender(root registry.Key, id string) error {
	return setStrings(root, senderKey(id), [2]string{"DisplayName", "External Gateway"})
}

// clickCommand starts this instance with the link as a plain argument: flag parsing stops at "--".
func clickCommand(exe, dataDir, buildDir, installDir string) string {
	return syscall.EscapeArg(exe) + " -tray -data-dir " + syscall.EscapeArg(dataDir) + " -build-dir " + syscall.EscapeArg(buildDir) +
		" -install-dir " + syscall.EscapeArg(installDir) + ` -- "%1"`
}

// registerClick registers the link type behind the notification's button (EG0131 D3).
func registerClick(root registry.Key, id, exe, dataDir, buildDir, installDir string) error {
	key := `Software\Classes\` + linkType(id)
	if err := setStrings(root, key, [2]string{"", "URL:External Gateway"}, [2]string{"URL Protocol", ""}); err != nil {
		return err
	}
	return setStrings(root, key+`\shell\open\command`, [2]string{"", clickCommand(exe, dataDir, buildDir, installDir)})
}

// register writes the sender and the click action of this instance under root.
func (a *app) register(root registry.Key, exe string) {
	id := instanceID(a.dataDir)
	a.sender, a.clickID = psSender, ""
	if err := registerSender(root, id); err != nil {
		log.Printf("register the notification sender: %v", err)
	} else {
		a.sender = senderName(id)
	}
	if exe == "" {
		log.Print("register the click action: the executable's path is unknown")
	} else if err := registerClick(root, id, exe, absPath(a.dataDir), absPath(a.buildDir), absPath(a.installDir)); err != nil {
		log.Printf("register the click action: %v", err)
	} else {
		a.clickID = id
	}
}

func (a *app) senderID() string {
	if a.sender == "" {
		return psSender
	}
	return a.sender
}

// toastSpec is one notification; Button and Launch are empty without a click action.
type toastSpec struct {
	Title, Body    string
	Reminder       bool // stays on screen until dismissed or clicked
	Launch, Button string
	Tag, Group     string
}

func toastXML(t toastSpec) string {
	x := "<toast"
	if t.Launch != "" {
		x += " launch='" + xmlEscape(t.Launch) + "' activationType='protocol'"
	}
	if t.Reminder {
		x += " scenario='reminder'"
	}
	x += "><visual><binding template='ToastGeneric'><text>" + xmlEscape(t.Title) + "</text><text>" + xmlEscape(t.Body) + "</text></binding></visual>"
	if t.Button != "" {
		x += "<actions><action content='" + xmlEscape(t.Button) + "' arguments='" + xmlEscape(t.Launch) + "' activationType='protocol'/>" +
			"<action activationType='system' arguments='dismiss' content=''/></actions>"
	}
	return x + "</toast>"
}

// psQuote makes a PowerShell single-quoted string; PowerShell also ends one at a typographic quote.
func psQuote(s string) string {
	for _, q := range []string{"'", "\u2018", "\u2019", "\u201a", "\u201b"} {
		s = strings.ReplaceAll(s, q, q+q)
	}
	return "'" + s + "'"
}

const toastTypes = `[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
`

func runPowerShell(script string) {
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, c := range u {
		b[i*2] = byte(c)
		b[i*2+1] = byte(c >> 8)
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-EncodedCommand", base64.StdEncoding.EncodeToString(b))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	cmd.Start()
}

func toastScript(sender string, t toastSpec) string {
	script := toastTypes + `[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
$x = New-Object Windows.Data.Xml.Dom.XmlDocument
$x.LoadXml(` + psQuote(toastXML(t)) + `)
$t = New-Object Windows.UI.Notifications.ToastNotification $x
`
	if t.Tag != "" {
		script += "$t.Tag = " + psQuote(t.Tag) + "\n$t.Group = " + psQuote(t.Group) + "\n"
	}
	return script + "[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier(" + psQuote(sender) + ").Show($t)"
}

// raiseToast shows a notification under sender; a test replaces it.
var raiseToast = func(sender string, t toastSpec) { runPowerShell(toastScript(sender, t)) }

// removeToast takes the sign-in notification of ws away; a test replaces it.
var removeToast = func(sender, ws string) { runPowerShell(removeScript(sender, ws)) }

func removeScript(sender, ws string) string {
	return toastTypes + "[Windows.UI.Notifications.ToastNotificationManager]::History.Remove(" +
		psQuote(toastTag(ws)) + ", " + psQuote(toastGroup) + ", " + psQuote(sender) + ")"
}

func toastTag(ws string) string { return sha256Hex(ws)[:16] }

// toast raises a plain notification under the app's own name.
func (a *app) toast(title, body string) {
	raiseToast(a.senderID(), toastSpec{Title: title, Body: body})
}

func (a *app) redeployDone(err error) {
	if err != nil {
		a.toast("External Gateway: re-deploy failed", err.Error())
		return
	}
	a.toast("External Gateway", "Re-deployed; the gateways were restarted")
}

// signinSpec is the sign-in notification of ws (EG0131 D8). It holds neither a
// sign-in link nor the session key: its own link names the workspace only.
func (a *app) signinSpec(ws string, rows []consentRow) toastSpec {
	var sites []string
	for _, r := range rows {
		sites = append(sites, r.Site)
	}
	slices.Sort(sites)
	sites = slices.Compact(sites)
	names, verb := andList(sites), "do not work"
	switch {
	case len(sites) == 1:
		verb = "does not work"
	case len(sites) > 2:
		names = sites[0] + ", " + sites[1] + " and " + strconv.Itoa(len(sites)-2) + " more"
	}
	t := toastSpec{Title: "Sign in to Google for " + ws, Body: names + " " + verb + " until you sign in.", Tag: toastTag(ws), Group: toastGroup}
	if a.clickID == "" {
		t.Body += " Open External Gateway and click Sign in to Google."
		return t
	}
	t.Reminder = true
	t.Launch = linkType(a.clickID) + ":signin?ws=" + url.QueryEscape(ws)
	t.Button = "Sign in to Google"
	return t
}
