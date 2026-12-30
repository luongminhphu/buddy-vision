import SwiftUI

/// Whether Claude on the person's computer reads how the app is doing. It is connected on that computer, since a phone can't run Claude Code.
struct DiagnosisView: View {
    let api: API
    @State private var now: Diagnosis?
    @State private var stopping = false
    @State private var busy = false
    @State private var failed: String?
    @State private var error: Error?

    nonisolated private struct Diagnosis: Decodable {
        var on: Bool
        var createdAt, expiresAt, usedAt: Int // 0 for never
    }

    var body: some View {
        SoftForm {
            if let now {
                Section {
                    if now.on, now.usedAt > 0 {
                        Label("Đã kết nối", systemImage: "checkmark.circle.fill").font(.headline)
                        Text("Claude đọc lần cuối \(ago(now.usedAt)). Mã hết hạn \(when(now.expiresAt)).")
                    } else {
                        Label(now.on ? "Đang chờ Claude kết nối" : now.createdAt > 0 ? "Mã đã hết hạn" : "Chưa kết nối", systemImage: now.on ? "ellipsis.circle" : "circle.dashed").font(.headline)
                        Text("Hãy mở trang này trên máy tính sẽ dùng Claude. Điện thoại không chạy được Claude Code.")
                    }
                    if let page = URL(string: "/#/settings/diagnosis", relativeTo: api.base)?.absoluteURL {
                        ShareLink(item: page) { Text("Gửi trang này sang máy tính").frame(maxWidth: .infinity, minHeight: 30) }.prominent()
                    }
                    if now.on { Button("Tắt kết nối", role: .destructive) { stopping = true }.removes().disabled(busy) }
                } footer: { Text("Claude Code trên máy tính của bạn đọc số liệu của app đang chạy để tìm lỗi và chỗ chậm, rồi giúp bạn sửa code. Claude chỉ đọc, không đổi được gì.") }
                Section("Claude đọc được") { Text("Lỗi, tốc độ xử lý, dung lượng và tốc độ cơ sở dữ liệu, tình trạng, hãng và firmware của camera.") }
                Section { Text("Hình, video, mật khẩu, API key, tên người, tên camera, địa chỉ, câu hỏi cho Trợ lý nhà và ai đã xem gì.") } header: { Text("Không gửi đi") }
                    footer: { Text("Mã dùng được 30 ngày. Mỗi lần Claude đọc đều hiện trong Hoạt động.") }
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
        .navigationTitle("Chẩn đoán").navigationBarTitleDisplayMode(.inline).tip("diagnosis")
        .confirmationDialog("Tắt kết nối?", isPresented: $stopping, titleVisibility: .visible) { Button("Tắt kết nối", role: .destructive, action: stop) } message: { Text("Mã đang dùng ngừng hoạt động ngay.") }
        .errorAlert($error)
        .task {
            repeat { await load() } while (try? await Task.sleep(for: .seconds(5))) != nil // the computer connects meanwhile
        }
    }

    private func load() async {
        do { now = try await api.get("/api/diagnosis"); failed = nil } catch where !error.isCancellation { failed = error.localizedDescription } catch {}
    }

    private func stop() {
        busy = true
        Task {
            defer { busy = false }
            do { try await api.perform("DELETE", "/api/diagnosis") } catch { self.error = error }
            await load()
        }
    }
}
