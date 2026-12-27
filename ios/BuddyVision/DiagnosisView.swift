import SwiftUI

/// Lets Claude on the person's computer read how the app is doing. The key is shown once, when it is made.
struct DiagnosisView: View {
    let api: API
    @State private var now: Diagnosis?
    @State private var command: String?
    @State private var asking: Ask?
    @State private var busy = false
    @State private var leaving = false
    @Environment(\.dismiss) private var dismiss
    @State private var failed: String?
    @State private var error: Error?

    nonisolated private struct Diagnosis: Decodable {
        var on: Bool
        var createdAt, expiresAt, usedAt: Int // 0 for never
        var url: String
        var key: String?
    }

    private enum Ask { case renew, stop }

    var body: some View {
        SoftForm {
            if let now {
                Section {
                    LabeledContent("Trạng thái", value: now.on ? tr("Đang bật") : now.createdAt > 0 ? tr("Mã đã hết hạn") : tr("Đang tắt"))
                    if now.on {
                        LabeledContent("Hết hạn", value: Date(timeIntervalSince1970: TimeInterval(now.expiresAt)).formatted(date: .abbreviated, time: .shortened))
                        LabeledContent("Claude đọc lần cuối", value: now.usedAt > 0 ? ago(now.usedAt) : tr("Chưa đọc lần nào"))
                    }
                } footer: { Text("Claude Code trên máy tính của bạn đọc số liệu của app đang chạy để tìm lỗi và chỗ chậm, rồi giúp bạn sửa code. Claude chỉ đọc, không đổi được gì.") }
                if let command {
                    Section {
                        Steps(list: [tr("Gửi lệnh dưới đây sang máy tính đã cài Claude Code, rồi chạy trong cửa sổ dòng lệnh."), tr("Mở Claude Code trong thư mục code của Buddy Vision."), tr("Hỏi, ví dụ: Dùng buddy-vision để tìm lỗi và chỗ chậm nhất trong app.")]).font(.subheadline)
                        Text(verbatim: command).font(.footnote.monospaced()).textSelection(.enabled)
                        ShareLink(item: command) { Text("Gửi lệnh sang máy tính").frame(maxWidth: .infinity, minHeight: 30) }.prominent()
                    } footer: { Text("Lệnh có mã kết nối và chỉ hiện một lần. Ai có mã này đều đọc được số liệu bên dưới, nên chỉ gửi cho chính bạn.") }
                }
                Section {
                    let button = Button { if now.on { asking = .renew } else { make() } } label: {
                        if busy { ProgressView().frame(maxWidth: .infinity) } else { Text(now.createdAt > 0 ? "Tạo mã mới" : "Bật và tạo mã kết nối").frame(maxWidth: .infinity, minHeight: 30) }
                    }
                    if command == nil { button.prominent() } else { button } // sending the command comes first
                    if now.on { Button("Tắt kết nối", role: .destructive) { asking = .stop }.removes().frame(maxWidth: .infinity) }
                } footer: { Text("Mã dùng được 30 ngày. Mỗi lần Claude đọc đều hiện trong Hoạt động.") }
                    .disabled(busy)
                Section("Claude đọc được") { Text("Lỗi, tốc độ xử lý, dung lượng và tốc độ cơ sở dữ liệu, tình trạng, hãng và firmware của camera.") }
                Section("Không gửi đi") { Text("Hình, video, mật khẩu, API key, tên người, tên camera, địa chỉ, câu hỏi cho Trợ lý nhà và ai đã xem gì.") }
            }
        }
        .overlay {
            if now == nil {
                if let failed {
                    ContentUnavailableView {
                        Label("Chưa tải được dữ liệu", systemImage: "wifi.slash")
                    } description: { Text(failed) } actions: { Button("Thử lại") { Task { await load() } }.prominent() }
                } else { ProgressView() }
            }
        }
        .navigationTitle("Chẩn đoán bằng Claude").navigationBarTitleDisplayMode(.inline)
        .confirmationDialog(Text(asking == .stop ? "Tắt kết nối? Mã đang dùng ngừng hoạt động ngay." : "Tạo mã mới? Mã đang dùng ngừng hoạt động ngay."),
                            isPresented: Binding(get: { asking != nil }, set: { if !$0 { asking = nil } }), titleVisibility: .visible) {
            if asking == .stop { Button("Tắt kết nối", role: .destructive) { stop() } } else { Button("Tạo mã mới") { make() } }
        }
        .navigationBarBackButtonHidden(command != nil)
        .toolbar { if command != nil { ToolbarItem(placement: .cancellationAction) { Button("Đóng") { leaving = true } } } }
        .confirmationDialog("Bạn đã gửi lệnh đi chưa? Lệnh không hiện lại lần nữa.", isPresented: $leaving, titleVisibility: .visible) { Button("Đã gửi, đóng trang này") { dismiss() } }
        .errorAlert($error)
        .task { await load() }
    }

    private func load() async {
        do { now = try await api.get("/api/diagnosis"); failed = nil } catch where !error.isCancellation { failed = error.localizedDescription } catch {}
    }

    private func make() {
        run {
            let made: Diagnosis = try await api.send("PUT", "/api/diagnosis", [String: String]())
            now = made
            command = made.key.map { "claude mcp add --transport http --scope user buddy-vision \(made.url) --header \"Authorization: Bearer \($0)\"" }
        }
    }

    private func stop() {
        run {
            try await api.perform("DELETE", "/api/diagnosis")
            command = nil
            await load()
        }
    }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        Task {
            defer { busy = false }
            do { try await work() } catch { self.error = error }
        }
    }
}
