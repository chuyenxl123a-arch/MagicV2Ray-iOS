# Magic V2Ray v8.0 for iOS (GitHub Actions IPA Builder)

Dự án port **Magic V2Ray v8.0** sang **iOS** sử dụng nguyên bản giao diện WebUI (`webroot/`), cầu nối REST API Go tương thích 100% với `remote-shim.js` / `remote-override.js` / `native-shim.js`, lõi **Xray-core tùy biến** (`vincentng295/Xray-core` nhánh `huskydg/xhuskydg`), và **Network Extension (`NEPacketTunnelProvider` + `HevSocks5Tunnel`)**.

## Tính năng đã tích hợp đầy đủ
- **Giao diện WebUI gốc 100%:** Tiếng Việt / Tiếng Anh, Dark/Light, danh sách cờ `flags_w40`, trình sửa node đầy đủ, kéo thả sắp xếp node, chế độ Professional Mode.
- **Lõi Xray-core v26.12.22 (`huskydg/xhuskydg`):** Đầy đủ VLESS, VMess, Trojan, Shadowsocks, WireGuard (+ WARP), Hysteria2, MASQUE, SNI Spoofing (`decoy222`, `low-ttl`, Auto Spoof SNI), TCP final mask, Multi-hop, Policy Groups (kèm Failover), DNS-over-TLS, FakeDNS.
- **Đầy đủ API nội bộ & tính năng iOS gốc:**
  - Bật / Tắt / **Soft Reload** VPN không rớt kết nối khi đổi node hay sửa Routing/Hosts.
  - Import Subscription (hiện quota `Subscription-Userinfo`, tự động cập nhật nền mỗi giờ).
  - **Check HTTP** (Observatory gRPC chạy in-process), **Check IP**, **TCPing** (đã chuẩn hóa loopback `127.0.0.1` cho iOS).
  - **Quản lý GeoIP/GeoSite:** Đóng gói sẵn `geoip.dat` & `geosite.dat`, hỗ trợ tải cập nhật online và nhập tệp `.dat` từ ứng dụng Tệp iPhone (`/api/geo/chunk`).
  - **Thống kê lưu lượng thực tế (Traffic Monitor):** Đọc trực tiếp bộ đếm byte TX/RX của giao diện `utun` qua Darwin `getifaddrs`.
  - **Clipboard gốc iOS (`UIPasteboard`)** và **Xuất Log `.zip` / Sao lưu cài đặt `.json`** qua bảng Chia sẻ (iOS Share Sheet).
  - **Tối ưu RAM cho Network Extension:** Giới hạn heap Go `28 MB`, GC `20%` để không vượt trần 50 MB RAM của Apple.

## Cách tải lên GitHub và xuất file `.ipa`

1. Giải nén tệp `MagicV2Ray-iOS.zip` trên máy tính.
2. Tạo một repository mới trên GitHub (ví dụ `MagicV2Ray-iOS`) và đẩy toàn bộ nội dung bên trong thư mục `MagicV2Ray-iOS/` lên nhánh `main`:
   ```bash
   cd MagicV2Ray-iOS
   git init
   git branch -M main
   git add .
   git commit -m "Initial Magic V2Ray v8.0 iOS"
   git remote add origin https://github.com/<TEN_GITHUB>/MagicV2Ray-iOS.git
   git push -u origin main
   ```
3. Mở tab **Actions** trên GitHub -> chọn **Build MagicV2Ray v8.0 iOS IPA** -> bấm **Run workflow**.
   - Nếu chứng chỉ UDID yêu cầu **Bundle ID** hoặc **App Group ID** riêng, nhập trực tiếp vào 2 ô đầu vào trước khi chạy.
4. Sau khoảng 10-15 phút khi build báo tích xanh, cuộn xuống cuối trang mục **Artifacts** và tải gói **`MagicV2Ray-v8-iOS-Unsigned`**, giải nén để lấy file `.ipa`.

## Lưu ý khi ký bằng chứng chỉ UDID (ESign / Feather / Sideloadly)
- Chứng chỉ `.mobileprovision` bắt buộc phải có quyền **Network Extension (`packet-tunnel-provider`)** và **App Groups**.
- **Không** bật tùy chọn xóa PlugIns/Extensions khi ký để giữ nguyên `PacketTunnel.appex`.

## Giấy phép
Phát hành theo giấy phép **GNU GPL v3.0** (xem `LICENSE`), dựa trên mã nguồn gốc của **HuskyDG / vincentng295**.
