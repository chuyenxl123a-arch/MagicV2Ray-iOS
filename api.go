package magicbridge

import (
	"archive/zip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Same keys as Magic V2Ray RemoteApi.FILES & desktop/api.go.
var dataFiles = map[string]string{
	"profiles":    "profiles.base64",
	"active":      "active_config.txt",
	"settings":    "settings.base64",
	"config":      "config.v3.json",
	"hosts":       "hosts",
	"excludelist": "excludelist.txt",
	"bypassiface": "bypassIface.txt",
	"autocheck":   "autocheck_sublist.txt",
	"pending":     "pending_sublist.txt",
	"iphunt":      "ip_hunt.list",
}

func body(r *http.Request) map[string]any {
	m := map[string]any{}
	_ = json.NewDecoder(r.Body).Decode(&m)
	return m
}

func str(m map[string]any, k string) string  { s, _ := m[k].(string); return s }
func num(m map[string]any, k string) float64 { f, _ := m[k].(float64); return f }

func currentStatus() string {
	if hostCtrl == nil {
		return "stopped"
	}
	s := hostCtrl.FetchStatus()
	if s == "" {
		return "stopped"
	}
	return s
}

func routes(mux *http.ServeMux) {
	ok := func(w http.ResponseWriter, m map[string]any) { m["ok"] = true; reply(w, 200, m) }

	mux.HandleFunc("GET /api/session", func(w http.ResponseWriter, r *http.Request) {
		ok(w, map[string]any{"csrf": csrfToken})
	})

	// platform="pc" disables the remote login/logout overlay and enables trafficStats + openUrl,
	// while socks="127.0.0.1:10809" satisfies iOS loopback rules (127.0.0.1 and port >= 1024).
	mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, r *http.Request) {
		ok(w, map[string]any{
			"mode":     "nonroot",
			"platform": "pc",
			"version":  "v8.0-ios",
			"moddir":   "/mv/mod",
			"datadir":  "/mv/data",
			"stubdir":  "/mv/stubs",
			"socks":    "127.0.0.1:10809",
		})
	})

	mux.HandleFunc("/api/proxy/{verb}", func(w http.ResponseWriter, r *http.Request) {
		verb := r.PathValue("verb")
		if verb != "status" && r.Method != http.MethodPost {
			reply(w, 405, map[string]any{"ok": false})
			return
		}
		var errMsg string
		if hostCtrl != nil {
			switch verb {
			case "start":
				errMsg = hostCtrl.StartTunnel()
			case "stop":
				hostCtrl.StopTunnel()
			case "restart":
				hostCtrl.StopTunnel()
				time.Sleep(400 * time.Millisecond)
				errMsg = hostCtrl.StartTunnel()
			case "reload":
				if currentStatus() == "running" {
					errMsg = hostCtrl.ReloadTunnel()
				} else {
					errMsg = hostCtrl.StartTunnel()
				}
			case "reapply":
				if currentStatus() == "running" {
					errMsg = hostCtrl.ReloadTunnel()
				}
			}
		} else if verb != "status" {
			errMsg = "VPN controller not initialized"
		}

		s := currentStatus()
		code := 0
		if verb == "status" {
			code = map[string]int{"running": 0, "stopped": 1, "crashed": 2}[s]
		}
		if errMsg != "" {
			code = 1
			appendAppLog(dataDir, "[magicv2ray] "+errMsg)
		}
		reply(w, 200, map[string]any{
			"ok":    code == 0,
			"code":  code,
			"out":   s + "\n",
			"err":   errMsg,
			"state": s,
		})
	})

	mux.HandleFunc("/api/files/{key}", func(w http.ResponseWriter, r *http.Request) {
		name, found := dataFiles[r.PathValue("key")]
		if !found {
			reply(w, 404, map[string]any{"ok": false, "error": "unknown file"})
			return
		}
		p := filepath.Join(dataDir, name)
		var err error
		switch r.Method {
		case http.MethodGet:
			b, e := os.ReadFile(p)
			if e != nil && !errors.Is(e, os.ErrNotExist) {
				err = e
				break
			}
			ok(w, map[string]any{"exists": e == nil, "content": string(b)})
			return
		case http.MethodPut:
			s, isStr := body(r)["content"].(string)
			if !isStr {
				err = errors.New("content required")
				break
			}
			if err = os.WriteFile(p+".tmp", []byte(s), 0600); err == nil {
				err = os.Rename(p+".tmp", p)
			}
		case http.MethodDelete:
			if e := os.Remove(p); e != nil && !errors.Is(e, os.ErrNotExist) {
				err = e
			}
		}
		if err != nil {
			reply(w, 500, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		ok(w, map[string]any{})
	})

	mux.HandleFunc("/api/log", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			clearLogFile(dataDir)
			ok(w, map[string]any{})
			return
		}
		n, err := strconv.Atoi(r.URL.Query().Get("lines"))
		if err != nil || n < 1 || n > 5000 {
			n = 200
		}
		ok(w, map[string]any{"text": readLogTail(dataDir, n)})
	})

	mux.HandleFunc("POST /api/resolve", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		ips, _ := net.DefaultResolver.LookupHost(ctx, str(body(r), "host"))
		if len(ips) > 8 {
			ips = ips[:8]
		}
		reply(w, 200, map[string]any{"ok": len(ips) > 0, "ips": ips})
	})

	mux.HandleFunc("POST /api/tcping", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		ms := int64(-1)
		timeout := time.Duration(max(200, min(10000, num(b, "timeoutMs")))) * time.Millisecond
		for _, h := range strings.Split(str(b, "host"), ",") {
			t := time.Now()
			c, err := net.DialTimeout("tcp", net.JoinHostPort(strings.TrimSpace(h), strconv.Itoa(int(num(b, "port")))), timeout)
			if err == nil {
				_ = c.Close()
				ms = max(1, time.Since(t).Milliseconds())
				break
			}
		}
		reply(w, 200, map[string]any{"ok": ms >= 0, "ms": ms})
	})

	mux.HandleFunc("POST /api/http", httpFetch)

	mux.HandleFunc("POST /api/open", func(w http.ResponseWriter, r *http.Request) {
		u, err := url.Parse(str(body(r), "url"))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			reply(w, 400, map[string]any{"ok": false})
			return
		}
		if hostCtrl != nil {
			hostCtrl.LaunchBrowser(u.String())
		}
		ok(w, map[string]any{})
	})

	// Native iOS clipboard endpoints used by ios-shim.js + native-shim.js.
	mux.HandleFunc("GET /api/clipboard", func(w http.ResponseWriter, r *http.Request) {
		txt := ""
		if hostCtrl != nil {
			txt = hostCtrl.ReadClipboard()
		}
		ok(w, map[string]any{"text": txt})
	})
	mux.HandleFunc("POST /api/clipboard", func(w http.ResponseWriter, r *http.Request) {
		if hostCtrl != nil {
			hostCtrl.WriteClipboard(str(body(r), "text"))
		}
		ok(w, map[string]any{})
	})

	// Native iOS Export Logs (.zip) & Export Settings Backup (.json) via Share Sheet.
	mux.HandleFunc("POST /api/export/logs", exportLogsHandler)
	mux.HandleFunc("POST /api/export/file", exportSingleFileHandler)

	// iOS sandbox does not allow enumerating installed apps; return empty list gracefully.
	mux.HandleFunc("GET /api/apps", func(w http.ResponseWriter, r *http.Request) {
		ok(w, map[string]any{"apps": []map[string]any{}})
	})

	// In-process throw-away Xray instance for "Check IP".
	mux.HandleFunc("POST /api/probe/start", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		cfg, err := base64.StdEncoding.DecodeString(str(b, "config"))
		h := "p" + strconv.Itoa(int(num(b, "slot")))
		if err == nil {
			err = startProbeInstance(h, cfg)
		}
		if err != nil {
			reply(w, 500, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		time.Sleep(300 * time.Millisecond)
		ok(w, map[string]any{"handle": h})
	})

	mux.HandleFunc("POST /api/probe/stop", func(w http.ResponseWriter, r *http.Request) {
		stopProbeInstance(str(body(r), "handle"))
		ok(w, map[string]any{})
	})

	// In-process Observatory probe for "Check HTTP".
	mux.HandleFunc("POST /api/probe/obs", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		cfg, err := base64.StdEncoding.DecodeString(str(b, "config"))
		if err != nil {
			reply(w, 400, map[string]any{"ok": false, "error": "bad base64"})
			return
		}
		inst, apiListen, err := startObsInstance(cfg)
		if err != nil {
			reply(w, 500, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		defer func() { _ = inst.Close() }()
		wait := time.Duration(max(1000, min(30000, num(b, "waitMs")))) * time.Millisecond
		ok(w, map[string]any{"out": waitObservatory(r.Context(), apiListen, wait)})
	})

	mux.HandleFunc("GET /api/latency", func(w http.ResponseWriter, r *http.Request) {
		ok(w, map[string]any{"running": false, "time": "", "addr": addrText()})
	})

	mux.HandleFunc("GET /api/net/addr", func(w http.ResponseWriter, r *http.Request) {
		ok(w, map[string]any{"text": addrText()})
	})

	// Real-time utun byte counters from iOS Darwin getifaddrs via Swift TunnelHost.
	mux.HandleFunc("GET /api/traffic/host", func(w http.ResponseWriter, r *http.Request) {
		if hostCtrl != nil {
			raw := hostCtrl.FetchTraffic()
			if strings.HasPrefix(strings.TrimSpace(raw), "{") {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(200)
				_, _ = io.WriteString(w, raw)
				return
			}
		}
		reply(w, 200, map[string]any{"ok": currentStatus() == "running", "iface": "utun", "tx": 0, "rx": 0})
	})

	geoRoutes(mux)

	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 501, map[string]any{"ok": false, "error": "not available on iOS"})
	})
}

func exportLogsHandler(w http.ResponseWriter, r *http.Request) {
	b := body(r)
	filesMap, _ := b["files"].(map[string]any)
	exportDir := filepath.Join(dataDir, "exports")
	_ = os.MkdirAll(exportDir, 0700)
	zipName := fmt.Sprintf("MagicV2Ray-logs-%s.zip", time.Now().Format("20060102-150405"))
	zipPath := filepath.Join(exportDir, zipName)

	f, err := os.Create(zipPath)
	if err != nil {
		reply(w, 500, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	zw := zip.NewWriter(f)
	for name, val := range filesMap {
		clean := filepath.Base(name)
		if clean == "" || clean == "." || clean == ".." {
			continue
		}
		if s, ok := val.(string); ok {
			if wtr, err := zw.Create(clean); err == nil {
				_, _ = io.WriteString(wtr, s)
			}
		}
	}
	if logBytes, err := os.ReadFile(filepath.Join(dataDir, "xray.log")); err == nil && len(logBytes) > 0 {
		if wtr, err := zw.Create("xray.log"); err == nil {
			_, _ = wtr.Write(logBytes)
		}
	}
	if addr := addrText(); addr != "" {
		if wtr, err := zw.Create("network.txt"); err == nil {
			_, _ = io.WriteString(wtr, addr)
		}
	}
	_ = zw.Close()
	_ = f.Close()

	if hostCtrl != nil {
		hostCtrl.ShareFile(zipPath)
	}
	reply(w, 200, map[string]any{"ok": true, "path": zipName})
}

func exportSingleFileHandler(w http.ResponseWriter, r *http.Request) {
	b := body(r)
	name := filepath.Base(str(b, "name"))
	if name == "" || name == "." || name == ".." {
		name = "magicv2ray-backup.json"
	}
	exportDir := filepath.Join(dataDir, "exports")
	_ = os.MkdirAll(exportDir, 0700)
	dst := filepath.Join(exportDir, name)
	if err := os.WriteFile(dst, []byte(str(b, "content")), 0600); err != nil {
		reply(w, 500, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if hostCtrl != nil {
		hostCtrl.ShareFile(dst)
	}
	reply(w, 200, map[string]any{"ok": true, "path": name})
}

// httpFetch mirrors Magic V2Ray HttpBridge for subscriptions, latency checks, and IP checks.
func httpFetch(w http.ResponseWriter, r *http.Request) {
	o := body(r)
	start := time.Now()
	var ttfb int64
	fail := func(msg string) {
		m, _ := json.Marshal(map[string]any{"ok": false, "error": msg})
		reply(w, 200, map[string]any{"code": 1, "body": "", "meta": string(m)})
	}
	u, err := url.Parse(str(o, "url"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		fail("bad URL")
		return
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	tr := &http.Transport{}
	defer tr.CloseIdleConnections()
	if socks := str(o, "socks"); socks != "" {
		socks = normalizeLoopback(socks)
		h, _, err := net.SplitHostPort(socks)
		if ip := net.ParseIP(h); err != nil || ip == nil || !ip.IsLoopback() {
			fail("SOCKS address not allowed")
			return
		}
		tr.Proxy = http.ProxyURL(&url.URL{Scheme: "socks5", Host: socks})
		if ip := net.ParseIP(u.Hostname()); u.Hostname() == "localhost" || (ip != nil && (ip.IsLoopback() || ip.IsLinkLocalUnicast())) {
			fail("local address not allowed")
			return
		}
	} else {
		dialer.Control = func(_, addr string, _ syscall.RawConn) error {
			h, _, _ := net.SplitHostPort(addr)
			if ip := net.ParseIP(h); ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
				return errors.New("local address not allowed")
			}
			return nil
		}
		tr.DialContext = dialer.DialContext
	}
	limit := int(max(0, min(5, num(o, "maxRedirects"))))
	if _, set := o["maxRedirects"]; !set {
		limit = 3
	}
	timeout := num(o, "timeoutMs")
	if timeout == 0 {
		timeout = 15000
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   time.Duration(min(60000, timeout)) * time.Millisecond,
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) > limit {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
	method := str(o, "method")
	if method == "" {
		method = "GET"
	}
	req, err := http.NewRequestWithContext(r.Context(), method, u.String(), strings.NewReader(str(o, "body")))
	if err != nil {
		fail(err.Error())
		return
	}
	if hs, _ := o["headers"].(map[string]any); hs != nil {
		for k, v := range hs {
			if s, ok := v.(string); ok {
				req.Header.Set(k, s)
			}
		}
	}
	res, err := client.Do(req)
	if err != nil {
		fail(err.Error())
		return
	}
	ttfb = max(1, time.Since(start).Milliseconds())
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		fail(err.Error())
		return
	}
	headers := map[string]string{}
	for k := range res.Header {
		headers[strings.ToLower(k)] = res.Header.Get(k)
	}
	meta, _ := json.Marshal(map[string]any{
		"ok":       true,
		"status":   res.StatusCode,
		"url":      res.Request.URL.String(),
		"finalUrl": res.Request.URL.String(),
		"userinfo": res.Header.Get("Subscription-Userinfo"),
		"headers":  headers,
		"size":     len(data),
		"ttfbMs":   ttfb,
		"totalMs":  time.Since(start).Milliseconds(),
	})
	text := string(data)
	if str(o, "encoding") == "base64" {
		text = base64.StdEncoding.EncodeToString(data)
	}
	reply(w, 200, map[string]any{"code": 0, "body": text, "meta": string(meta)})
}
