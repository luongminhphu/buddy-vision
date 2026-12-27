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

struct SpokesView: View {
    let api: API
    @State private var spokes: [Spoke]?
    @State private var adding = false
    @State private var renaming: Spoke?
    @State private var name = ""
    @State private var removing: Spoke?
    @State private var replacing: Spoke?
    @State private var installing: Spoke?
    @State private var filling: Spoke? // gets cameras
    @State private var error: Error?

    var body: some View {
        SoftForm {
            if let spokes {
                Section {
                    GoButton(title: "Thêm nhà", busy: false) { name = ""; adding = true }
                } footer: {
                    VStack(alignment: .leading, spacing: 8) {
                        Text("Xem camera ở nhà khác ngay trong app này. Mỗi nhà cần một thiết bị nhỏ luôn cắm điện, gọi là Spoke.")
                        Text("Kết nối được mã hoá TLS 1.3 và chỉ đi từ nhà đó về đây, nên không phải mở cổng router.")
                    }
                }
                ForEach(spokes) { home($0) }
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("Nhà từ xa").navigationBarTitleDisplayMode(.inline).tip("homes")
        .refreshable { await load() }
        .alert("Thêm nhà", isPresented: $adding) {
            TextField("Nhà ba mẹ", text: $name)
            Button("Huỷ", role: .cancel) {}
            Button("Tiếp tục") { link("/api/spokes", ["name": name]) }.disabled(blank)
        } message: { Text("Cắm một Raspberry Pi 4 ở nhà đó. Nó tự tìm camera và nối về đây. Không phải chỉnh router.") }
        .alert("Đổi tên", isPresented: Binding(get: { renaming != nil }, set: { if !$0 { renaming = nil } }), presenting: renaming) { home in
            TextField("Tên nhà", text: $name)
            Button("Huỷ", role: .cancel) {}
            Button("Lưu") { run { try await api.perform("PUT", "/api/spokes/\(home.id)", ["name": name]) } }.disabled(blank)
        }
        .confirmationDialog("Gỡ \(removing?.name ?? "")?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }), titleVisibility: .visible, presenting: removing) { home in
            Button("Gỡ", role: .destructive) { run { try await api.perform("DELETE", "/api/spokes/\(home.id)") } }
        } message: { home in
            Text(home.cameras > 0 ? "\(home.cameras) camera ở đó cũng bị xoá khỏi Buddy Vision, cùng sự kiện đã lưu. Muốn có lại thì phải cài từ đầu." : "Thiết bị ở đó không nối được nữa. Muốn có lại thì phải cài từ đầu.")
        }
        .confirmationDialog("Tạo thẻ nhớ cho thiết bị mới?", isPresented: Binding(get: { replacing != nil }, set: { if !$0 { replacing = nil } }), titleVisibility: .visible, presenting: replacing) { home in
            Button("Tiếp tục") { link("/api/spokes/\(home.id)/link") }
        } message: { _ in Text("Thiết bị đang dùng vẫn chạy cho tới khi thiết bị mới được cắm. Camera giữ nguyên.") }
        .sheet(item: $installing, onDismiss: { Task { await load() } }) { InstallView(api: api, home: $0) }
        .sheet(item: $filling, onDismiss: { Task { await load() } }) { AddCamerasView(api: api, home: $0) }
        .task {
            repeat { await load(quiet: spokes != nil) } while (try? await Task.sleep(for: .seconds(15))) != nil
        }
        .errorAlert($error)
    }

    private var blank: Bool { name.trimmingCharacters(in: .whitespaces).isEmpty }

    private func home(_ home: Spoke) -> some View {
        Section {
            Lamp(mark: home.online ? .good : home.joinedAt > 0 ? .bad : .quiet, text: home.online ? tr("Đang nối") : home.joinedAt > 0 ? tr("Mất kết nối") : tr("Chờ cắm thiết bị"))
            LabeledContent("Camera", value: home.cameras > 0 ? home.cameras.formatted() : tr("Chưa thêm"))
            if !home.host.isEmpty { LabeledContent("Thiết bị", value: home.host) }
            if let networks = home.networks, !networks.isEmpty { LabeledContent("Mạng ở đó", value: networks.joined(separator: ", ")) }
            if home.joinedAt > 0, !home.online {
                LabeledContent("Lần cuối thấy", value: when(home.lastSeen))
                Text("Kiểm tra thiết bị ở đó còn điện và còn dây mạng không. Khi có mạng lại, nó tự nối trong vòng một phút.")
            }
            if home.online { GoButton(title: "Thêm camera ở đây", busy: false) { filling = home } }
            if home.joinedAt == 0 { GoButton(title: "Cài thiết bị", busy: false) { link("/api/spokes/\(home.id)/link") } }
        } header: {
            HStack {
                Text(home.name)
                Spacer()
                Menu {
                    Button("Đổi tên", systemImage: "pencil") { name = home.name; renaming = home }
                    if home.joinedAt > 0 { Button("Thay thiết bị", systemImage: "arrow.clockwise") { replacing = home } }
                    Button("Gỡ", systemImage: "trash", role: .destructive) { removing = home }
                } label: { Label("Tuỳ chọn cho \(home.name)", systemImage: "ellipsis").labelStyle(.iconOnly).frame(width: 44, height: 44) }
            }
        }
    }

    /// Makes the link that joins a home, and shows what to do with it.
    private func link(_ path: String, _ body: [String: String] = [:]) {
        Task { do { installing = try await api.send("POST", path, body) } catch { self.error = error } }
    }

    private func run(_ work: @escaping () async throws -> Void) {
        Task {
            do { try await work() } catch { self.error = error }
            await load()
        }
    }

    private func load(quiet: Bool = false) async {
        do { spokes = try await api.get("/api/spokes") } catch where !error.isCancellation { if !quiet { self.error = error } } catch {}
    }
}

/// From the link to a home that is there. It watches by itself, so nobody has to come back and press something.
private struct InstallView: View {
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
