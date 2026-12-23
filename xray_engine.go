package magicbridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"

	"github.com/xtls/xray-core/core"
	_ "github.com/xtls/xray-core/main/distro/all"
)

const (
	iosSocksPort     = 10808
	iosTestSocksPort = 10809
)

var (
	xrayMu       sync.Mutex
	xrayInstance *core.Instance

	probeMu sync.Mutex
	probes  = map[string]*core.Instance{}
)

// InitMemoryLimit keeps Go heap below Apple's 50 MB Network Extension cap.
func InitMemoryLimit(mb int) {
	if mb <= 0 {
		mb = 28
	}
	debug.SetGCPercent(20)
	debug.SetMemoryLimit(int64(mb) * 1024 * 1024)
}

func appendAppLog(dir, line string) {
	if dir == "" {
		return
	}
	p := filepath.Join(dir, "xray.log")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line)
	if !strings.HasSuffix(line, "\n") {
		_, _ = f.WriteString("\n")
	}
}

func readLogTail(dir string, lines int) string {
	if dir == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(dir, "xray.log"))
	if err != nil {
		return ""
	}
	parts := strings.SplitAfter(string(b), "\n")
	if len(parts) > lines+1 {
		parts = parts[len(parts)-lines-1:]
	}
	return strings.Join(parts, "")
}

func clearLogFile(dir string) {
	if dir == "" {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, "xray.log"), nil, 0600)
}

func stripLinuxSockopt(node any) {
	switch v := node.(type) {
	case map[string]any:
		if sockopt, ok := v["sockopt"].(map[string]any); ok {
			delete(sockopt, "mark")
			delete(sockopt, "tproxy")
			delete(sockopt, "interface")
		}
		for _, val := range v {
			stripLinuxSockopt(val)
		}
	case []any:
		for _, item := range v {
			stripLinuxSockopt(item)
		}
	}
}

// sanitizeRunConfig adapts Magic V2Ray's config.v3.json for iOS PacketTunnel:
// - Converts tun/tun-in inbound to socks on 127.0.0.1:10808 (preserving sniffing & FakeDNS)
// - Normalizes socks-test-in to 127.0.0.1:10809 (iOS lo0 only binds 127.0.0.1 and ports >= 1024)
// - Strips Linux-only sockopt fields (mark, tproxy, interface)
// - Writes Xray logs to shared App Group xray.log
func sanitizeRunConfig(rawJSON string, dir string) (string, error) {
	var cfg map[string]any
	dec := json.NewDecoder(strings.NewReader(rawJSON))
	dec.UseNumber()
	if err := dec.Decode(&cfg); err != nil {
		return "", err
	}

	logPath := filepath.Join(dir, "xray.log")
	if info, err := os.Stat(logPath); err == nil && info.Size() > 2<<20 {
		_ = os.WriteFile(logPath, nil, 0600)
	}
	if logObj, ok := cfg["log"].(map[string]any); ok {
		if lvl, _ := logObj["loglevel"].(string); lvl != "none" {
			logObj["error"] = logPath
		}
	} else {
		cfg["log"] = map[string]any{
			"loglevel": "warning",
			"error":    logPath,
		}
	}

	hasMainSocks := false
	hasTestSocks := false
	inbounds, _ := cfg["inbounds"].([]any)
	for _, item := range inbounds {
		inb, ok := item.(map[string]any)
		if !ok {
			continue
		}
		proto, _ := inb["protocol"].(string)
		tag, _ := inb["tag"].(string)

		if proto == "tun" || tag == "tun-in" {
			inb["protocol"] = "socks"
			inb["listen"] = "127.0.0.1"
			inb["port"] = iosSocksPort
			inb["settings"] = map[string]any{
				"auth": "noauth",
				"udp":  true,
			}
			hasMainSocks = true
		} else if tag == "socks-test-in" {
			inb["listen"] = "127.0.0.1"
			inb["port"] = iosTestSocksPort
			hasTestSocks = true
		} else if listen, ok := inb["listen"].(string); ok {
			if ip := net.ParseIP(listen); ip != nil && ip.IsLoopback() {
				inb["listen"] = "127.0.0.1"
			}
		}
	}

	if !hasMainSocks {
		inbounds = append([]any{map[string]any{
			"tag":      "tun-in",
			"protocol": "socks",
			"listen":   "127.0.0.1",
			"port":     iosSocksPort,
			"settings": map[string]any{"auth": "noauth", "udp": true},
			"sniffing": map[string]any{
				"enabled":      true,
				"destOverride": []string{"http", "tls", "quic", "fakedns"},
			},
		}}, inbounds...)
	}
	if !hasTestSocks {
		inbounds = append(inbounds, map[string]any{
			"tag":      "socks-test-in",
			"protocol": "socks",
			"listen":   "127.0.0.1",
			"port":     iosTestSocksPort,
			"settings": map[string]any{"auth": "noauth", "udp": true},
		})
	}
	cfg["inbounds"] = inbounds

	stripLinuxSockopt(cfg)

	out, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// sanitizeProbeConfig adapts a throw-away probe config (Check HTTP / Check IP) for iOS in-process execution.
func sanitizeProbeConfig(raw []byte) ([]byte, string, error) {
	var cfg map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&cfg); err != nil {
		return nil, "", err
	}
	var apiListen string
	if apiObj, ok := cfg["api"].(map[string]any); ok {
		if l, ok := apiObj["listen"].(string); ok && l != "" {
			nl := normalizeLoopback(l)
			apiObj["listen"] = nl
			apiListen = nl
		}
	}
	if inbounds, ok := cfg["inbounds"].([]any); ok {
		for _, item := range inbounds {
			inb, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if l, ok := inb["listen"].(string); ok {
				if ip := net.ParseIP(l); ip != nil && ip.IsLoopback() {
					inb["listen"] = "127.0.0.1"
				}
			}
		}
	}
	stripLinuxSockopt(cfg)
	out, err := json.Marshal(cfg)
	return out, apiListen, err
}

// StartXray starts or soft-reloads Xray-core inside PacketTunnel.appex.
func StartXray(configJSON, dir, geoPath string) string {
	xrayMu.Lock()
	defer xrayMu.Unlock()

	if xrayInstance != nil {
		_ = xrayInstance.Close()
		xrayInstance = nil
		debug.FreeOSMemory()
	}

	if geoPath != "" {
		_ = os.Setenv("xray.location.asset", geoPath)
	}
	InitMemoryLimit(28)

	iosJSON, err := sanitizeRunConfig(configJSON, dir)
	if err != nil {
		msg := "ERR_SANITIZE: " + err.Error()
		appendAppLog(dir, "[magicv2ray] "+msg)
		return msg
	}

	cfg, err := core.LoadConfig("json", strings.NewReader(iosJSON))
	if err != nil {
		msg := "ERR_CONFIG: " + err.Error()
		appendAppLog(dir, "[magicv2ray] "+msg)
		return msg
	}

	srv, err := core.New(cfg)
	if err != nil {
		msg := "ERR_INIT: " + err.Error()
		appendAppLog(dir, "[magicv2ray] "+msg)
		return msg
	}

	if err := srv.Start(); err != nil {
		msg := "ERR_START: " + err.Error()
		appendAppLog(dir, "[magicv2ray] "+msg)
		return msg
	}

	xrayInstance = srv
	appendAppLog(dir, fmt.Sprintf("[magicv2ray] Xray started (SOCKS 127.0.0.1:%d, test 127.0.0.1:%d)", iosSocksPort, iosTestSocksPort))
	return "OK"
}

// StopXray stops the active Xray-core instance and releases memory.
func StopXray() {
	xrayMu.Lock()
	defer xrayMu.Unlock()
	if xrayInstance != nil {
		_ = xrayInstance.Close()
		xrayInstance = nil
	}
	debug.FreeOSMemory()
}

func startProbeInstance(handle string, raw []byte) error {
	clean, _, err := sanitizeProbeConfig(raw)
	if err != nil {
		return err
	}
	_ = os.Setenv("xray.location.asset", geoDir())
	cfg, err := core.LoadConfig("json", bytes.NewReader(clean))
	if err != nil {
		return err
	}
	inst, err := core.New(cfg)
	if err != nil {
		return err
	}
	if err := inst.Start(); err != nil {
		return err
	}
	probeMu.Lock()
	if old := probes[handle]; old != nil {
		_ = old.Close()
	}
	probes[handle] = inst
	probeMu.Unlock()
	return nil
}

func stopProbeInstance(handle string) {
	probeMu.Lock()
	if inst := probes[handle]; inst != nil {
		_ = inst.Close()
		delete(probes, handle)
	}
	probeMu.Unlock()
}

func startObsInstance(raw []byte) (*core.Instance, string, error) {
	clean, apiListen, err := sanitizeProbeConfig(raw)
	if err != nil {
		return nil, "", err
	}
	if apiListen == "" {
		return nil, "", fmt.Errorf("missing api.listen")
	}
	_ = os.Setenv("xray.location.asset", geoDir())
	cfg, err := core.LoadConfig("json", bytes.NewReader(clean))
	if err != nil {
		return nil, "", err
	}
	inst, err := core.New(cfg)
	if err != nil {
		return nil, "", err
	}
	if err := inst.Start(); err != nil {
		return nil, "", err
	}
	return inst, apiListen, nil
}
