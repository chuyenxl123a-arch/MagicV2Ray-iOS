package magicbridge

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// TunnelHost is implemented in Swift (WebViewController) and passed to StartWebServer.
// Method names intentionally avoid leading acronyms or Objective-C reserved prefixes.
type TunnelHost interface {
	StartTunnel() string
	StopTunnel()
	ReloadTunnel() string
	FetchStatus() string
	FetchTraffic() string
	ReadClipboard() string
	WriteClipboard(text string)
	LaunchBrowser(target string)
	ShareFile(path string)
}

var (
	serverMu     sync.Mutex
	webServerURL string
	webrootDir   string
	dataDir      string
	bundleGeoDir string
	csrfToken    string
	hostPort     string
	hostCtrl     TunnelHost
)

func randHex() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "0123456789abcdef0123456789abcdef"
	}
	return hex.EncodeToString(b)
}

func reply(w http.ResponseWriter, code int, v map[string]any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// guard protects local API calls with Host and CSRF header checks.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hostPort != "" && r.Host != hostPort {
			http.Error(w, "bad host", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-MV-CSRF") != csrfToken {
			http.Error(w, "csrf", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
		next.ServeHTTP(w, r)
	})
}

// serveIndex injects remote-shim.js, ios-shim.js, and remote-override.js into index.html
// so the unmodified Android WebUI runs natively inside iOS WKWebView.
func serveIndex(w http.ResponseWriter) {
	b, err := os.ReadFile(filepath.Join(webrootDir, "index.html"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s := string(b)
	if i := strings.Index(s, "<script"); i >= 0 {
		s = s[:i] + "<script src=\"remote-shim.js\"></script>\n    <script src=\"ios-shim.js\"></script>\n    " + s[i:]
	}
	s = strings.Replace(s, `<script src="main.js"></script>`,
		"<script src=\"main.js\"></script>\n    <script src=\"remote-override.js\"></script>", 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, s)
}

func appHandler() http.Handler {
	mux := http.NewServeMux()
	routes(mux)
	files := http.FileServer(http.Dir(webrootDir))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.html" || r.URL.Path == "/" {
			serveIndex(w)
			return
		}
		files.ServeHTTP(w, r)
	})
	return guard(mux)
}

// StartWebServer starts the embedded local HTTP server for WKWebView.
// Returns "http://127.0.0.1:<port>/index.html" or "ERR:<reason>".
func StartWebServer(webroot, data, geoBundle string, ctrl TunnelHost) string {
	serverMu.Lock()
	defer serverMu.Unlock()

	if webServerURL != "" {
		hostCtrl = ctrl
		return webServerURL
	}

	webrootDir = webroot
	dataDir = data
	bundleGeoDir = geoBundle
	hostCtrl = ctrl
	csrfToken = randHex()

	_ = os.MkdirAll(filepath.Join(dataDir, "location_assets"), 0700)
	seedGeo()

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "ERR:" + err.Error()
	}
	hostPort = ln.Addr().String()
	webServerURL = "http://" + hostPort + "/index.html"

	srv := &http.Server{Handler: appHandler()}
	go func() {
		_ = srv.Serve(ln)
	}()
	go subLoop()

	return webServerURL
}
