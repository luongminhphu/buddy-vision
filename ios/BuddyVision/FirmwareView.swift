import SwiftUI
import UniformTypeIdentifiers

/// What one camera runs, and what the server knows about newer versions.
nonisolated struct Firmware: Codable, Identifiable, Equatable {
    var cameraId: String
    var manufacturer = ""
    var model = ""
    var firmware = ""
    var hardware = ""
    var state = "" // new, found (the server cannot fetch it), latest, file, none, lost or busy
    var latest = ""
    var changes = "" // the maker's own words
    var upload = false // takes a file from here
    var note = ""
    var page = "" // the maker's page for it
    var device = "" // the camera's own page
    var checkedAt: Int? // 0 when the camera was not reached
    var id: String { cameraId }
    var newer: Bool { ["new", "found"].contains(state) }

    /// A file for another model can ruin a camera, so its name is compared before it is sent.
    func looksWrong(_ file: String) -> Bool {
        let plain = { (text: String) in text.lowercased().filter { $0.isASCII && ($0.isLetter || $0.isNumber) } }
        return !plain(model).isEmpty && !plain(file).contains(plain(model))
    }
}

nonisolated struct Upgrade: Codable, Equatable {
    var cameraId: String
    var by: String
    var from: String
    var to: String
    var state: String // downloading, sending, installing, restarting, done or failed
    var percent: Int
    var message: String
    var startedAt: Int
    var endedAt: Int
    var running: Bool { endedAt == 0 }
}

/// What each camera runs, and how to update it. Every update is confirmed here by an admin, one camera at a time.
struct FirmwareView: View {
    let api: API
    @State private var rows: [Firmware]?
    @State private var jobs: [Upgrade] = []
    @State private var cameras: [Camera] = []
    @State private var failed: String?
    @State private var away = false // the upgrades could not be asked about just now
    @State private var chosen: Chosen?
    @State private var scanning = false

    fileprivate struct Chosen: Identifiable {
        var firmware: Firmware
        var name: String
        var byHand: Bool
        var id: String { firmware.id }
    }

    var body: some View {
        SoftList {
            if rows != nil, let failed { Label(failed, systemImage: "wifi.slash") } else if rows != nil, away { Label("Mất liên lạc với máy chủ. Đang thử lại.", systemImage: "wifi.slash") }
            if let rows, !rows.isEmpty {
                Section {
                    Group {
                        if let last = rows.compactMap(\.checkedAt).filter({ $0 > 0 }).min() {
                            Text("App tự tìm bản mới mỗi ngày. Lần gần nhất \(when(Date(timeIntervalSince1970: TimeInterval(last)))).")
                        } else { Text("App tự tìm bản mới mỗi ngày.") }
                    }
                    .font(.footnote).foregroundStyle(Color.muted)
                    Button { Task { await look("?scan") } } label: {
                        HStack {
                            Label("Kiểm tra lại", systemImage: "arrow.clockwise")
                            if scanning { ProgressView().accessibilityLabel("Đang hỏi từng camera. Có thể mất nửa phút.") }
                        }
                    }
                    .disabled(scanning)
                }
            }
            ForEach(rows ?? []) { row in Section { camera(row) } }
        }
        .overlay {
            if rows == nil {
                if let failed {
                    ContentUnavailableView {
                        Label("Chưa đọc được firmware", systemImage: "wifi.slash")
                    } description: { Text(failed) } actions: { Button("Thử lại") { Task { await look() } }.prominent() }
                } else { ProgressView("Đang hỏi từng camera. Có thể mất nửa phút.") }
            } else if rows?.isEmpty == true { ContentUnavailableView("Chưa có camera", systemImage: "web.camera") }
        }
        .navigationTitle("Firmware camera").navigationBarTitleDisplayMode(.inline).tip("firmware")
        .refreshable { await look("?scan") }
        .sheet(item: $chosen) { chosen in UpgradeForm(api: api, chosen: chosen) { await poll() } }
        .task { await look() }
        .task {
            while !Task.isCancelled {
                await poll()
                try? await Task.sleep(for: .seconds(3))
            }
        }
    }

    @ViewBuilder
    private func camera(_ row: Firmware) -> some View {
        let name = cameras.first { $0.id == row.cameraId }?.name ?? row.cameraId, job = jobs.first { $0.cameraId == row.cameraId }
        let byHand = !["new", "latest"].contains(row.state) || job?.state == "failed" // the maker's own answer comes first
        VStack(alignment: .leading, spacing: 6) {
            Label(name, systemImage: ["new": "arrow.up.circle", "found": "arrow.up.circle", "latest": "checkmark.circle", "lost": "wifi.slash"][row.state] ?? "web.camera").font(.headline)
            if !row.about.isEmpty { Text(row.about).font(.subheadline).foregroundStyle(Color.muted) }
            if !row.firmware.isEmpty { Text("Đang chạy \(row.firmware)").font(.subheadline).foregroundStyle(Color.muted) }
            if let job, job.running {
                Text(step(job) + (job.percent > 0 ? ", \(job.percent)%" : "") + ". " + tr("Đừng tắt nguồn camera."))
                if job.percent > 0 { ProgressView(value: Double(min(job.percent, 100)), total: 100) } else { ProgressView() }
            } else {
                if row.newer { Text("Có bản mới \(row.latest)").fontWeight(.semibold) }
                if row.state == "latest" { Text("Đã là bản mới nhất của hãng") }
                if !row.note.isEmpty { Text(row.note) }
                if let job, job.state == "done" { Text("Đã nâng cấp từ \(job.from) lên \(job.to), \(job.by) xác nhận \(ago(job.startedAt))").font(.subheadline).foregroundStyle(Color.muted) }
                if let job, job.state == "failed" { Label("Lần nâng cấp \(ago(job.startedAt)) không xong. \(job.message)", systemImage: "exclamationmark.triangle") }
            }
        }
        .accessibilityElement(children: .combine)
        if job?.running != true {
            let busy = jobs.contains(where: \.running)
            if row.state == "new" { Button("Nâng cấp", systemImage: "arrow.up.circle") { chosen = Chosen(firmware: row, name: name, byHand: false) }.disabled(busy).accessibilityLabel("Nâng cấp \(name)") }
            if byHand, row.upload { Button("Tải file lên", systemImage: "square.and.arrow.up") { chosen = Chosen(firmware: row, name: name, byHand: true) }.disabled(busy).accessibilityLabel("Tải file firmware lên cho \(name)") }
            if byHand, let page = web(row.page) { Link(destination: page) { Label("Trang của hãng", systemImage: "safari") } }
            if let page = web(row.device) { Link(destination: page) { Label("Trang của camera", systemImage: "safari") } }
        }
    }

    private func web(_ text: String) -> URL? { URL(string: text).flatMap { ["http", "https"].contains($0.scheme) ? $0 : nil } }

    private func step(_ job: Upgrade) -> String {
        switch job.state {
        case "downloading": tr("Camera đang tải firmware từ hãng")
        case "sending": tr("Đang gửi file tới camera")
        case "restarting": tr("Camera đang khởi động lại")
        default: tr("Camera đang cài firmware")
        }
    }

    private func look(_ how: String = "") async {
        scanning = !how.isEmpty
        defer { scanning = false }
        do {
            cameras = try await api.get("/api/cameras")
            let got: [Firmware] = try await api.get("/api/firmware\(how)")
            rows = (got.filter(\.newer) + got.filter { !$0.newer }).map { row in // a camera at work says nothing about itself
                guard row.state == "busy", var before = rows?.first(where: { $0.id == row.id }) else { return row }
                before.state = "busy"
                return before
            }
            failed = nil
        } catch where !error.isCancellation { failed = error.localizedDescription } catch {}
    }

    private func poll() async {
        guard let now: [Upgrade] = try? await api.get("/api/firmware/upgrades") else {
            away = !Task.isCancelled
            return
        }
        away = false
        let ended = jobs.contains(where: \.running) && !now.contains(where: \.running)
        jobs = now
        if ended { await look() }
    }
}

nonisolated extension Firmware {
    var about: String { [manufacturer, model, hardware.isEmpty ? "" : tr("phần cứng \(hardware)")].filter { !$0.isEmpty }.joined(separator: ", ") }
}

private struct UpgradeForm: View {
    let api: API
    let chosen: FirmwareView.Chosen
    var begun: () async -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var file: (name: String, data: Data)?
    @State private var picking = false
    @State private var sure = false
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        let row = chosen.firmware
        NavigationStack {
            SoftForm {
                Section {
                    LabeledContent("Mẫu", value: row.about)
                    LabeledContent("Đang chạy", value: row.firmware)
                    if !chosen.byHand { LabeledContent("Bản mới", value: row.latest) }
                    if !chosen.byHand, !row.changes.isEmpty { DisclosureGroup("Hãng ghi gì về bản này") { Text(row.changes).font(.subheadline) } }
                }
                if chosen.byHand {
                    Section {
                        Button(file?.name ?? tr("Chọn file firmware"), systemImage: "doc") { picking = true }
                        if let file, row.looksWrong(file.name) {
                            Label("Tên file không có chữ \(row.model). Hãy chắc chắn file này dành cho camera của bạn.", systemImage: "exclamationmark.triangle")
                        }
                    } header: { Text("File firmware lấy từ hãng") } footer: { Text("File .zip, .dav, .bin, .img hoặc .pak, tối đa 128 MB") }
                }
                Section {
                    Label("Camera mất hình vài phút và tự khởi động lại. Đừng tắt nguồn cho tới khi xong. Mất điện giữa chừng hoặc sai file có thể làm hỏng camera.", systemImage: "powerplug")
                    Toggle(chosen.byHand ? "Tôi đã đối chiếu model, phiên bản phần cứng và vùng bán của camera với file này" : "Tôi đồng ý nâng cấp camera này lên bản mới", isOn: $sure)
                    Button(action: start) {
                        if busy { ProgressView().frame(maxWidth: .infinity) } else { Text("Xác nhận nâng cấp").frame(maxWidth: .infinity, minHeight: 30) }
                    }
                    .prominent().disabled(!sure || busy || chosen.byHand && file == nil)
                }
            }
            .navigationTitle("Nâng cấp \(chosen.name)?").navigationBarTitleDisplayMode(.inline)
            .cancels(file != nil || sure, busy: busy)
            .fileImporter(isPresented: $picking, allowedContentTypes: [.data]) { picked in
                do { file = try Self.read(picked.get()) } catch { self.error = error }
            }
            .errorAlert($error)
        }
    }

    private static func read(_ url: URL) throws -> (String, Data) {
        let open = url.startAccessingSecurityScopedResource()
        defer { if open { url.stopAccessingSecurityScopedResource() } }
        guard try url.resourceValues(forKeys: [.fileSizeKey]).fileSize ?? 0 <= 128 << 20 else { throw APIError(code: "size", message: tr("File lớn hơn 128 MB nên không gửi được.")) }
        return (url.lastPathComponent, try Data(contentsOf: url))
    }

    private func start() {
        busy = true
        Task {
            defer { busy = false }
            do {
                let row = chosen.firmware
                if let file, chosen.byHand {
                    var parts = URLComponents()
                    parts.path = "/api/cameras/\(row.cameraId)/firmware"
                    parts.queryItems = [.init(name: "from", value: row.firmware), .init(name: "name", value: file.name)]
                    // A plus would reach the server as a space.
                    _ = try await api.data("PUT", (parts.string ?? parts.path).replacingOccurrences(of: "+", with: "%2B"), file.data)
                } else {
                    try await api.perform("POST", "/api/cameras/\(row.cameraId)/firmware", ["from": row.firmware, "to": row.latest])
                }
                dismiss()
                await begun()
            } catch { self.error = error }
        }
    }
}
