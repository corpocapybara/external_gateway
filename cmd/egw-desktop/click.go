//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type options struct {
	buildDir, installDir, dataDir string
	helper, result, ws, action    string
	tray, restart                 bool
	port                          int
	args                          []string // what follows the flags: a clicked link
}

func parseFlags(args []string, output io.Writer) (options, error) {
	exeDir := "."
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	var o options
	f := flag.NewFlagSet("ExternalGateway", flag.ContinueOnError)
	f.SetOutput(output)
	f.StringVar(&o.buildDir, "build-dir", exeDir, "external_gateway checkout (config.<ws>.yaml, operations.<ws>.yaml, agent-keys.txt, deploy\\)")
	f.StringVar(&o.installDir, "install-dir", `C:\Program Files\external_gateway`, "gateway install dir (<ws>\\config.yaml)")
	f.BoolVar(&o.tray, "tray", false, "start in the tray without opening the window")
	f.StringVar(&o.helper, "helper", "", "internal: elevated helper action")
	f.StringVar(&o.result, "result", "", "internal: helper result file")
	f.StringVar(&o.ws, "ws", "", "internal: helper workspace")
	f.StringVar(&o.action, "action", "", "internal: helper service action")
	f.BoolVar(&o.restart, "restart", false, "internal: helper restarts the service after publishing")
	f.IntVar(&o.port, "port", 0, "UI port (default: random)")
	f.StringVar(&o.dataDir, "data-dir", filepath.Join(os.Getenv("APPDATA"), "ExternalGateway"), "settings, state and backups")
	err := f.Parse(args)
	o.args = f.Args()
	return o, err
}

// parseClick accepts exactly one argument, the link of this instance's
// notification, and reads only the workspace name from it (EG0131 D3).
func parseClick(args []string, id string) (ws string, ok bool) {
	if len(args) != 1 {
		return "", false
	}
	query, found := strings.CutPrefix(args[0], linkType(id)+":signin?")
	if !found {
		return "", false
	}
	q, err := url.ParseQuery(query)
	if err != nil || len(q["ws"]) != 1 || !validName.MatchString(q.Get("ws")) {
		return "", false
	}
	return q.Get("ws"), true
}

// claimInstance makes this process the app, keeping the click for trayReady, or
// hands over to the running one and returns false.
func (a *app) claimInstance(click string, tray bool, claim func(dataDir string) bool, forward func(ws string), signal func()) bool {
	if claim(a.dataDir) {
		a.startClick = click
		return true
	}
	if click != "" {
		forward(click)
	} else if !tray {
		signal()
	}
	return false
}

// forwardWait pauses between two tries; a test replaces it.
var forwardWait = time.Sleep

var allowSetForegroundWindow = windows.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow")

// forwardClick hands a click to the running instance, which may just be starting
// (EG0131 D4). When none answers within limit, a notification says so.
func (a *app) forwardClick(root registry.Key, ws string, limit, interval time.Duration) bool {
	allowSetForegroundWindow.Call(uintptr(0xFFFFFFFF)) // ASFW_ANY: the running app may come to the front
	body, _ := json.Marshal(map[string]string{"ws": ws})
	deadline := time.Now().Add(limit)
	for {
		if inst, ok := a.previousInstance(); ok {
			req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/api/consent-click", inst.Port), bytes.NewReader(body))
			req.Header.Set("X-Session", inst.Session)
			req.Header.Set("Content-Type", "application/json")
			c := http.Client{Timeout: max(time.Until(deadline), interval)}
			if resp, err := c.Do(req); err == nil {
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return true
				}
			}
		}
		if time.Until(deadline) <= interval {
			break
		}
		forwardWait(interval)
	}
	id := instanceID(a.dataDir)
	a.sender = psSender
	if k, err := registry.OpenKey(root, senderKey(id), registry.QUERY_VALUE); err == nil {
		k.Close()
		a.sender = senderName(id)
	}
	a.toast("External Gateway", "External Gateway does not answer. Quit it in the tray and start it again.")
	return false
}
