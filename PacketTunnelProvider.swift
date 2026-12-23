import NetworkExtension
import MagicCore
import Tun2SocksKit

class PacketTunnelProvider: NEPacketTunnelProvider {
    private let appGroupID = "group.com.custom.magicv2ray"

    private func loadActiveConfig(from containerURL: URL) -> String? {
        let v3 = containerURL.appendingPathComponent("config.v3.json")
        if let json = try? String(contentsOf: v3, encoding: .utf8), !json.isEmpty {
            return json
        }
        let v2 = containerURL.appendingPathComponent("config.v2.json")
        if let json = try? String(contentsOf: v2, encoding: .utf8), !json.isEmpty {
            return json
        }
        return nil
    }

    override func startTunnel(options: [String : NSObject]?, completionHandler: @escaping (Error?) -> Void) {
        guard let containerURL = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: appGroupID) else {
            completionHandler(NSError(domain: "MagicV2Ray", code: 1,
                userInfo: [NSLocalizedDescriptionKey: "Thieu App Group (\(appGroupID)). Hay kiem tra chung chi UDID."]))
            return
        }

        guard let configJSON = loadActiveConfig(from: containerURL) else {
            completionHandler(NSError(domain: "MagicV2Ray", code: 2,
                userInfo: [NSLocalizedDescriptionKey: "Chua co config.v3.json. Hay chon mot may chu trong app truoc."]))
            return
        }

        let geoDir = containerURL.appendingPathComponent("location_assets").path
        let result = MagicbridgeStartXray(configJSON, containerURL.path, geoDir)
        if result != "OK" {
            completionHandler(NSError(domain: "MagicV2Ray", code: 3,
                userInfo: [NSLocalizedDescriptionKey: result]))
            return
        }

        // Dat dai IP TUN rieng (172.19.0.1/30 va fd00:172:19::1/126) de tranh trung FakeDNS (198.18.0.0/15) va Gateway Magic
        let settings = NEPacketTunnelNetworkSettings(tunnelRemoteAddress: "127.0.0.1")
        settings.mtu = 1350

        let ipv4 = NEIPv4Settings(addresses: ["172.19.0.1"], subnetMasks: ["255.255.255.252"])
        ipv4.includedRoutes = [NEIPv4Route.default()]
        settings.ipv4Settings = ipv4

        let ipv6 = NEIPv6Settings(addresses: ["fd00:172:19::1"], networkPrefixLengths: [126])
        ipv6.includedRoutes = [NEIPv6Route.default()]
        settings.ipv6Settings = ipv6

        let dns = NEDNSSettings(servers: ["1.1.1.1", "8.8.8.8"])
        dns.matchDomains = [""]
        settings.dnsSettings = dns

        setTunnelNetworkSettings(settings) { error in
            if let error = error {
                MagicbridgeStopXray()
                completionHandler(error)
                return
            }

            let tunConfig = """
            tunnel:
              mtu: 1350
            socks5:
              port: 10808
              address: 127.0.0.1
              udp: 'udp'
            misc:
              task-stack-size: 20480
              log-level: warn
            """
            Socks5Tunnel.run(withConfig: .string(content: tunConfig)) { _ in }
            completionHandler(nil)
        }
    }

    override func stopTunnel(with reason: NEProviderStopReason, completionHandler: @escaping () -> Void) {
        Socks5Tunnel.quit()
        MagicbridgeStopXray()
        completionHandler()
    }

    // Soft Reload (doi node, sua Traffic/Routing/Hosts khong lam ngat ket noi VPN)
    override func handleAppMessage(_ messageData: Data, completionHandler: ((Data?) -> Void)?) {
        guard let cmd = String(data: messageData, encoding: .utf8) else {
            completionHandler?(nil)
            return
        }

        if cmd == "reload" {
            guard let dir = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: appGroupID),
                  let configJSON = loadActiveConfig(from: dir) else {
                completionHandler?("ERR_NO_CONFIG".data(using: .utf8))
                return
            }
            let geoDir = dir.appendingPathComponent("location_assets").path
            let res = MagicbridgeStartXray(configJSON, dir.path, geoDir)
            completionHandler?(res.data(using: .utf8))
            return
        }

        completionHandler?("OK".data(using: .utf8))
    }
}
