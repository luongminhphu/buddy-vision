import SwiftUI

// Other homes: a small device there, the spoke, links their cameras to this server.

nonisolated struct Spoke: Codable, Identifiable {
    var id: Int // 0 is the server's own network
    var name: String
    var online: Bool
    var host: String
    var networks: [String]?
    var cameras, joinedAt, lastSeen: Int // joinedAt is 0 until it was installed
    var link: String // shown once, when it is made
    var card: Bool // the server can make a memory card for a Raspberry Pi
    var lockedAt: Int? // 0 unless an admin shut its machine out; an older server says nothing

    var locked: Bool { (lockedAt ?? 0) > 0 }

    // Cameras in another home carry the number of their spoke behind the address: 192.168.1.20.s5.spoke
    /// The home an address is in.
    static func number(_ address: String) -> Int { address.firstMatch(of: #/\.s(\d+)\.spoke(?=[:/]|$)/#).flatMap { Int($0.1) } ?? 0 }
    /// The address as people know it.
    static func local(_ address: String) -> String { address.replacing(#/\.s\d+\.spoke(?=[:/]|$)/#, with: "") }
    /// The same address, in that home.
    static func address(_ address: String, in home: Int) -> String {
        home == 0 ? address : address.replacing(#/^((?:[A-Za-z]+:\/\/)?\d+\.\d+\.\d+\.\d+)(?=[:/]|$)/#) { "\($0.1).s\(home).spoke" }
    }
}

/// From the link to a home that is there. It watches by itself, so nobody has to come back and press something.
struct InstallView: View {
    let api: API
    var home: Spoke
    @State private var joined = false
    @State private var filling = false
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            SoftForm {
                Section {
                    if joined {
                        Label("\(home.name) đã nối.", systemImage: "checkmark.circle.fill")
                        GoButton(title: "Thêm camera ở đây", busy: false) { filling = true }
                    } else {
                        HStack(spacing: 12) { ProgressView(); Text("Đang chờ thiết bị nối về. Có thể đóng cửa sổ này, trong 30 ngày cắm lúc nào cũng được.") }
                    }
                }
                if home.card, let card {
                    Section("1. Tải ảnh thẻ nhớ") {
                        Text("Gửi liên kết này sang máy tính có khe đọc thẻ nhớ rồi mở để tải, khoảng 70 MB. File đã mang sẵn địa chỉ và khoá cho nhà này, đừng gửi cho người lạ.")
                        ShareLink(item: card) { Text("Gửi liên kết sang máy tính").frame(maxWidth: .infinity, minHeight: 30) }.prominent()
                    }
                    Section("2. Ghi vào thẻ nhớ") {
                        Text("Mở Raspberry Pi Imager, chọn Raspberry Pi 4, chọn Use custom rồi chọn file vừa tải. Thẻ từ 8 GB. Nếu Imager hỏi tuỳ chỉnh, chọn No.")
                        if let page = URL(string: "https://www.raspberrypi.com/software/") { ShareLink(item: page) { Label("Gửi trang tải Raspberry Pi Imager", systemImage: "square.and.arrow.up") } }
                    }
                    Section("3. Cắm ở nhà đó") { Text("Lắp thẻ, cắm dây mạng vào router, cắm nguồn. Khoảng 2 phút sau là xong, không phải đặt gì thêm.") }
                    Section { DisclosureGroup("Không có Raspberry Pi") { VStack(alignment: .leading, spacing: 12) { computer }.buttonStyle(.borderless) } }
                } else { Section { computer } }
            }
            .navigationTitle("Cài thiết bị cho \(home.name)").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Đóng") { dismiss() } } }
            .sheet(isPresented: $filling, onDismiss: { dismiss() }) { AddCamerasView(api: api, home: home) }
        }
        .task {
            while !joined, (try? await Task.sleep(for: .seconds(3))) != nil {
                let now: [Spoke]? = try? await api.get("/api/spokes")
                joined = now?.contains { $0.id == home.id && $0.online && $0.joinedAt > home.joinedAt } == true
            }
        }
    }

    /// At the address that this phone knows the server by.
    private var card: URL? { URL(string: home.link).flatMap { URL(string: $0.path() + "/raspberry-pi", relativeTo: api.base)?.absoluteURL } }

    @ViewBuilder
    private var computer: some View {
        Text("Mở liên kết này trên máy Windows hoặc Linux luôn bật ở nhà đó, hoặc gửi cho người ở đó. Liên kết dùng được một lần, trong 30 ngày.")
        Text(verbatim: home.link).font(.subheadline.monospaced()).textSelection(.enabled)
        CopyButton(title: "Sao chép liên kết", text: home.link)
        if let link = URL(string: home.link) { ShareLink(item: link) { Label("Gửi liên kết", systemImage: "square.and.arrow.up") } }
    }
}
