package magicbridge

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	maxGeoBytes = 256 << 20
	maxChunk    = 6 << 20
)

var geoName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,60}\.dat$`)

func geoDir() string { return filepath.Join(dataDir, "location_assets") }

func seedGeo() {
	if bundleGeoDir == "" {
		return
	}
	_ = os.MkdirAll(geoDir(), 0700)
	for _, n := range []string{"geoip.dat", "geosite.dat"} {
		dst := filepath.Join(geoDir(), n)
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(bundleGeoDir, n)); err == nil {
			_ = os.WriteFile(dst, b, 0600)
		}
	}
}

func validateAndInstallGeo(tmpPath, name string) string {
	info, err := os.Stat(tmpPath)
	if err != nil || info.Size() < 16 {
		_ = os.Remove(tmpPath)
		return "FAIL_SIZE"
	}
	f, err := os.Open(tmpPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		return "FAIL_FORMAT"
	}
	hdr := make([]byte, 1)
	n, _ := f.Read(hdr)
	_ = f.Close()
	if n < 1 || hdr[0] != 0x0a {
		_ = os.Remove(tmpPath)
		return "FAIL_FORMAT"
	}
	if os.Rename(tmpPath, filepath.Join(geoDir(), name)) != nil {
		_ = os.Remove(tmpPath)
		return "FAIL_DL"
	}
	return "OK"
}

func geoRoutes(mux *http.ServeMux) {
	done := func(w http.ResponseWriter, result string) {
		reply(w, 200, map[string]any{"ok": result == "OK", "result": result})
	}
	mux.HandleFunc("GET /api/geo", func(w http.ResponseWriter, r *http.Request) {
		entries, _ := os.ReadDir(geoDir())
		text := ""
		for _, e := range entries {
			info, err := e.Info()
			if err != nil || e.IsDir() || !geoName.MatchString(e.Name()) {
				continue
			}
			same := 0
			if bundleGeoDir != "" {
				a, _ := os.ReadFile(filepath.Join(geoDir(), e.Name()))
				if b, err := os.ReadFile(filepath.Join(bundleGeoDir, e.Name())); err == nil && bytes.Equal(a, b) {
					same = 1
				}
			}
			text += fmt.Sprintf("%s|%d|%d|%d\n", e.Name(), info.Size(), info.ModTime().Unix(), same)
		}
		reply(w, 200, map[string]any{"ok": true, "text": text})
	})
	mux.HandleFunc("POST /api/geo/delete", func(w http.ResponseWriter, r *http.Request) {
		n := str(body(r), "name")
		if !geoName.MatchString(n) {
			done(w, "FAIL")
			return
		}
		_ = os.Remove(filepath.Join(geoDir(), n))
		seedGeo()
		done(w, "OK")
	})
	mux.HandleFunc("POST /api/geo/rename", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		from, to := str(b, "from"), str(b, "to")
		if !geoName.MatchString(from) || !geoName.MatchString(to) {
			done(w, "FAIL")
			return
		}
		if _, err := os.Stat(filepath.Join(geoDir(), to)); err == nil && from != to {
			done(w, "EXISTS")
			return
		}
		if os.Rename(filepath.Join(geoDir(), from), filepath.Join(geoDir(), to)) != nil {
			done(w, "FAIL")
			return
		}
		seedGeo()
		done(w, "OK")
	})
	mux.HandleFunc("POST /api/geo/download", func(w http.ResponseWriter, r *http.Request) {
		u, err := url.Parse(str(body(r), "url"))
		var path string
		if err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			path, err = downloadGeo(u.String())
		} else {
			err = fmt.Errorf("bad URL")
		}
		if err != nil {
			reply(w, 200, map[string]any{"ok": false, "code": 1, "path": "", "meta": fmt.Sprintf(`{"ok":false,"error":%q}`, err)})
			return
		}
		reply(w, 200, map[string]any{"ok": true, "code": 0, "path": path, "meta": `{"ok":true}`})
	})
	mux.HandleFunc("POST /api/geo/install", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		src, n := str(b, "src"), str(b, "name")
		stage := filepath.Join(dataDir, "geo_stage")
		if !geoName.MatchString(n) || filepath.Dir(filepath.Clean(src)) != stage || !strings.HasSuffix(src, ".part") {
			done(w, "FAIL_DL")
			return
		}
		done(w, validateAndInstallGeo(src, n))
	})
	// Chunked upload for importing custom .dat files via iOS Files picker (remote-shim.js importGeoFile).
	mux.HandleFunc("POST /api/geo/chunk", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		n := str(b, "name")
		if !geoName.MatchString(n) {
			reply(w, 400, map[string]any{"ok": false, "error": "bad name"})
			return
		}
		offset := int64(num(b, "offset"))
		if offset < 0 || offset > maxGeoBytes {
			reply(w, 400, map[string]any{"ok": false, "error": "bad offset"})
			return
		}
		chunk, err := base64.StdEncoding.DecodeString(str(b, "data"))
		if err != nil {
			reply(w, 400, map[string]any{"ok": false, "error": "bad data"})
			return
		}
		if len(chunk) > maxChunk || offset+int64(len(chunk)) > maxGeoBytes {
			reply(w, 413, map[string]any{"ok": false, "error": "file too large"})
			return
		}
		_ = os.MkdirAll(geoDir(), 0700)
		tmp := filepath.Join(geoDir(), n+".new")
		if offset == 0 {
			_ = os.Remove(tmp)
		} else {
			info, err := os.Stat(tmp)
			if err != nil || info.Size() != offset {
				reply(w, 409, map[string]any{"ok": false, "error": "upload out of order"})
				return
			}
		}
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			reply(w, 500, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_, werr := f.Write(chunk)
		_ = f.Close()
		if werr != nil {
			reply(w, 500, map[string]any{"ok": false, "error": werr.Error()})
			return
		}
		last, _ := b["last"].(bool)
		if !last {
			info, _ := os.Stat(tmp)
			sz := int64(0)
			if info != nil {
				sz = info.Size()
			}
			reply(w, 200, map[string]any{"ok": true, "size": sz})
			return
		}
		done(w, validateAndInstallGeo(tmp, n))
	})
}

func downloadGeo(u string) (string, error) {
	res, err := (&http.Client{Timeout: 10 * time.Minute}).Get(u)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", fmt.Errorf("HTTP %d", res.StatusCode)
	}
	stage := filepath.Join(dataDir, "geo_stage")
	_ = os.MkdirAll(stage, 0700)
	p := filepath.Join(stage, "dl_"+randHex()[:16]+".part")
	f, err := os.Create(p)
	if err != nil {
		return "", err
	}
	n, err := io.Copy(f, io.LimitReader(res.Body, maxGeoBytes+1))
	_ = f.Close()
	if err == nil && (n == 0 || n > maxGeoBytes) {
		err = fmt.Errorf("bad file size")
	}
	if err != nil {
		_ = os.Remove(p)
		return "", err
	}
	return p, nil
}
