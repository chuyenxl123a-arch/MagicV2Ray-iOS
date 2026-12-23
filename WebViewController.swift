import UIKit
import WebKit
import NetworkExtension
import Darwin
import MagicCore

final class WebViewController: UIViewController, WKNavigationDelegate, WKUIDelegate, MagicbridgeTunnelHostProtocol {
    private let appGroupID = "group.com.custom.magicv2ray"
    private let tunnelBundleID = "com.custom.magicv2ray.tunnel"
    private let tunnelIPv4 = "172.19.0.1"

    private var webView: WKWebView!
    private var vpnManager: NETunnelProviderManager?
    private let managerLock = NSLock()

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .systemBackground
        setupWebView()
        loadOrCreateVPNManager { _ in }
        startEmbeddedWebServer()
    }

    private func sharedDataDir() -> String {
        if let container = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: appGroupID) {
            return container.path
        }
        return FileManager.default.urls(for: .documentDirectory, in: .userDomainMask).first!.path
    }

    private func setupWebView() {
        let config = WKWebViewConfiguration()
        config.allowsInlineMediaPlayback = true

        webView = WKWebView(frame: .zero, configuration: config)
        webView.navigationDelegate = self
        webView.uiDelegate = self
        webView.isOpaque = false
        webView.backgroundColor = .clear
        webView.scrollView.bounces = false
        webView.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(webView)

        NSLayoutConstraint.activate([
            webView.topAnchor.constraint(equalTo: view.safeAreaLayoutGuide.topAnchor),
            webView.bottomAnchor.constraint(equalTo: view.bottomAnchor),
            webView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            webView.trailingAnchor.constraint(equalTo: view.trailingAnchor)
        ])
    }

    private func startEmbeddedWebServer() {
        guard let webrootURL = Bundle.main.url(forResource: "webroot", withExtension: nil) else {
            showStartupError("Khong tim thay thu muc webroot trong goi ung dung.")
            return
        }
        let bundleGeoDir = Bundle.main.url(forResource: "Resources", withExtension: nil)?.path ?? ""
        let urlStr = MagicbridgeStartWebServer(webrootURL.path, sharedDataDir(), bundleGeoDir, self)
        if urlStr.hasPrefix("ERR:") {
            showStartupError("Khong the khoi dong WebUI server: \(urlStr)")
            return
        }
        if let url = URL(string: urlStr) {
            webView.load(URLRequest(url: url))
        }
    }

    private func showStartupError(_ message: String) {
        let html = "<html><body style='font-family:-apple-system;padding:24px;'><h3>Magic V2Ray</h3><p>\(message)</p></body></html>"
        DispatchQueue.main.async {
            self.webView.loadHTMLString(html, baseURL: nil)
        }
    }

    private func loadOrCreateVPNManager(completion: @escaping (NETunnelProviderManager?, Error?) -> Void) {
        NETunnelProviderManager.loadAllFromPreferences { [weak self] managers, error in
            guard let self = self else { return }
            if let error = error {
                completion(nil, error)
                return
            }
            if let existing = managers?.first(where: {
                ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == self.tunnelBundleID
            }) ?? managers?.first {
                self.managerLock.lock()
                self.vpnManager = existing
                self.managerLock.unlock()
                completion(existing, nil)
                return
            }

            let manager = NETunnelProviderManager()
            let proto = NETunnelProviderProtocol()
            proto.providerBundleIdentifier = self.tunnelBundleID
            proto.serverAddress = "Magic V2Ray"
            manager.protocolConfiguration = proto
            manager.localizedDescription = "Magic V2Ray"
            manager.isEnabled = true

            manager.saveToPreferences { saveErr in
                if let saveErr = saveErr {
                    completion(nil, saveErr)
                    return
                }
                manager.loadFromPreferences { loadErr in
                    self.managerLock.lock()
                    self.vpnManager = manager
                    self.managerLock.unlock()
                    completion(manager, loadErr)
                }
            }
        }
    }

    // MARK: - MagicbridgeTunnelHostProtocol (invoked by Go local HTTP server)

    func startTunnel() -> String {
        let sem = DispatchSemaphore(value: 0)
        var resultErr = ""
        var activeManager: NETunnelProviderManager?

        loadOrCreateVPNManager { manager, err in
            if let err = err {
                resultErr = err.localizedDescription
                sem.signal()
                return
            }
            guard let manager = manager else {
                resultErr = "Khong khoi tao duoc NETunnelProviderManager"
                sem.signal()
                return
            }
            manager.isEnabled = true
            manager.saveToPreferences { saveErr in
                if let saveErr = saveErr {
                    resultErr = saveErr.localizedDescription
                    sem.signal()
                    return
                }
                manager.loadFromPreferences { loadErr in
                    if let loadErr = loadErr {
                        resultErr = loadErr.localizedDescription
                        sem.signal()
                        return
                    }
                    do {
                        try manager.connection.startVPNTunnel()
                        activeManager = manager
                    } catch {
                        resultErr = error.localizedDescription
                    }
                    sem.signal()
                }
            }
        }

        _ = sem.wait(timeout: .now() + 15)
        if !resultErr.isEmpty {
            return resultErr
        }

        // Wait briefly for the extension to reach .connected (or fail back to .disconnected)
        if let mgr = activeManager {
            for _ in 0..<20 {
                let st = mgr.connection.status
                if st == .connected {
                    return ""
                }
                if st == .invalid {
                    return "VPN profile invalid"
                }
                Thread.sleep(forTimeInterval: 0.15)
            }
        }
        return ""
    }

    func stopTunnel() {
        managerLock.lock()
        let manager = vpnManager
        managerLock.unlock()
        manager?.connection.stopVPNTunnel()
    }

    func reloadTunnel() -> String {
        managerLock.lock()
        let manager = vpnManager
        managerLock.unlock()

        guard let session = manager?.connection as? NETunnelProviderSession,
              session.status == .connected else {
            return startTunnel()
        }

        let sem = DispatchSemaphore(value: 0)
        var resultErr = ""

        if let data = "reload".data(using: .utf8) {
            do {
                try session.sendProviderMessage(data) { response in
                    if let response = response, let text = String(data: response, encoding: .utf8), text != "OK" {
                        resultErr = text
                    }
                    sem.signal()
                }
            } catch {
                resultErr = error.localizedDescription
                sem.signal()
            }
        } else {
            sem.signal()
        }

        _ = sem.wait(timeout: .now() + 10)
        return resultErr
    }

    func fetchStatus() -> String {
        managerLock.lock()
        let status = vpnManager?.connection.status ?? .disconnected
        managerLock.unlock()
        switch status {
        case .connected, .connecting, .reasserting:
            return "running"
        default:
            return "stopped"
        }
    }

    // Reads real-time TX/RX bytes of Magic V2Ray's active utun interface using Darwin getifaddrs.
    func fetchTraffic() -> String {
        let isRunning = (fetchStatus() == "running")
        if !isRunning {
            return "{\"ok\":false,\"iface\":\"\",\"tx\":0,\"rx\":0}"
        }

        var ifaddr: UnsafeMutablePointer<ifaddrs>?
        guard getifaddrs(&ifaddr) == 0, let firstAddr = ifaddr else {
            return "{\"ok\":true,\"iface\":\"utun\",\"tx\":0,\"rx\":0}"
        }
        defer { freeifaddrs(ifaddr) }

        var targetIface: String?
        var ptr: UnsafeMutablePointer<ifaddrs>? = firstAddr
        while let current = ptr {
            let addr = current.pointee
            if let sa = addr.ifa_addr, sa.pointee.sa_family == UInt8(AF_INET) {
                var host = [CChar](repeating: 0, count: Int(NI_MAXHOST))
                if getnameinfo(sa, socklen_t(sa.pointee.sa_len), &host, socklen_t(host.count), nil, 0, NI_NUMERICHOST) == 0 {
                    let ip = String(cString: host)
                    if ip == tunnelIPv4 {
                        targetIface = String(cString: addr.ifa_name)
                        break
                    }
                }
            }
            ptr = addr.ifa_next
        }

        var tx: UInt64 = 0
        var rx: UInt64 = 0
        let matchName = targetIface ?? "utun"
        ptr = firstAddr
        while let current = ptr {
            let addr = current.pointee
            let name = String(cString: addr.ifa_name)
            if let sa = addr.ifa_addr, sa.pointee.sa_family == UInt8(AF_LINK), let rawData = addr.ifa_data {
                if (targetIface != nil && name == targetIface) || (targetIface == nil && name.hasPrefix("utun")) {
                    let data = rawData.assumingMemoryBound(to: if_data.self).pointee
                    tx = UInt64(data.ifi_obytes)
                    rx = UInt64(data.ifi_ibytes)
                    if targetIface != nil {
                        break
                    }
                }
            }
            ptr = addr.ifa_next
        }

        return "{\"ok\":true,\"iface\":\"\(matchName)\",\"tx\":\(tx),\"rx\":\(rx)}"
    }

    func readClipboard() -> String {
        if Thread.isMainThread {
            return UIPasteboard.general.string ?? ""
        }
        var value = ""
        DispatchQueue.main.sync {
            value = UIPasteboard.general.string ?? ""
        }
        return value
    }

    func writeClipboard(_ text: String?) {
        let value = text ?? ""
        DispatchQueue.main.async {
            UIPasteboard.general.string = value
        }
    }

    func launchBrowser(_ target: String?) {
        guard let target = target, let url = URL(string: target) else { return }
        DispatchQueue.main.async {
            UIApplication.shared.open(url, options: [:], completionHandler: nil)
        }
    }

    func shareFile(_ path: String?) {
        guard let path = path, !path.isEmpty else { return }
        let fileURL = URL(fileURLWithPath: path)
        DispatchQueue.main.async {
            let ac = UIActivityViewController(activityItems: [fileURL], applicationActivities: nil)
            if let pop = ac.popoverPresentationController {
                pop.sourceView = self.view
                pop.sourceRect = CGRect(x: self.view.bounds.midX, y: self.view.bounds.midY, width: 1, height: 1)
            }
            self.present(ac, animated: true)
        }
    }

    // MARK: - WKUIDelegate (native iOS alerts for WebUI alert/confirm/prompt)

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping () -> Void) {
        let alert = UIAlertController(title: "Magic V2Ray", message: message, preferredStyle: .alert)
        alert.addAction(UIAlertAction(title: "OK", style: .default) { _ in completionHandler() })
        present(alert, animated: true)
    }

    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (Bool) -> Void) {
        let alert = UIAlertController(title: "Magic V2Ray", message: message, preferredStyle: .alert)
        alert.addAction(UIAlertAction(title: "Cancel", style: .cancel) { _ in completionHandler(false) })
        alert.addAction(UIAlertAction(title: "OK", style: .default) { _ in completionHandler(true) })
        present(alert, animated: true)
    }

    func webView(_ webView: WKWebView, runJavaScriptTextInputPanelWithPrompt prompt: String,
                 defaultText: String?, initiatedByFrame frame: WKFrameInfo,
                 completionHandler: @escaping (String?) -> Void) {
        let alert = UIAlertController(title: "Magic V2Ray", message: prompt, preferredStyle: .alert)
        alert.addTextField { tf in tf.text = defaultText }
        alert.addAction(UIAlertAction(title: "Cancel", style: .cancel) { _ in completionHandler(nil) })
        alert.addAction(UIAlertAction(title: "OK", style: .default) { _ in
            completionHandler(alert.textFields?.first?.text)
        })
        present(alert, animated: true)
    }
}
